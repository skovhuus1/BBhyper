package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/gokrazy/rsync/rsyncclient"
	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
	"golang.org/x/time/rate"
)

const rsyncProfileSuffix = ".rsync.json"
const rsyncRepositoryMarker = ".bbhyper-rsync-v1"
const rsyncTempPrefix = ".bbhyper-rsync-incoming-"
const rsyncProtocolAllowance = 2 << 20

type rsyncRepositoryProfile sftpRepositoryProfile

type rsyncRepository struct {
	ctx      context.Context
	ssh      *ssh.Client
	end      func() bool
	profile  rsyncRepositoryProfile
	identity *age.X25519Identity
	limiter  *rate.Limiter
}

func loadRsyncProfile(root *os.Root, id string) (rsyncRepositoryProfile, error) {
	if !ValidID(id) {
		return rsyncRepositoryProfile{}, ErrRsyncRepository
	}
	raw, err := readMetadata(root, id+rsyncProfileSuffix, 24<<10)
	if err != nil {
		return rsyncRepositoryProfile{}, err
	}
	profile, err := readSFTPProfile(raw)
	if err != nil || profile.ID != id {
		return rsyncRepositoryProfile{}, ErrRsyncRepository
	}
	return rsyncRepositoryProfile(profile), nil
}

func connectRsyncRepository(ctx context.Context, profile rsyncRepositoryProfile) (*rsyncRepository, error) {
	identity, err := readOffsiteIdentity(profile.IdentityFile)
	if err != nil {
		return nil, err
	}
	credentialsPath, limit := profile.PasswordFile, int64(4096)
	if profile.SSHKeyFile != "" {
		credentialsPath, limit = profile.SSHKeyFile, 64<<10
	}
	secret, err := readPrivateConfig(credentialsPath, limit)
	if err != nil {
		return nil, errors.Join(ErrRsyncRepository, err)
	}
	defer clear(secret)
	auth, err := rsyncSSHAuth(secret, profile.SSHKeyFile != "")
	if err != nil {
		return nil, err
	}
	remote, err := newRsyncRepository(ctx, profile, auth)
	if err != nil {
		return nil, err
	}
	remote.identity = identity
	return remote, nil
}

func rsyncSSHAuth(raw []byte, key bool) (ssh.AuthMethod, error) {
	if !key && len(raw) > 0 {
		return ssh.Password(string(raw)), nil
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, errors.Join(ErrRsyncRepository, err)
	}
	return ssh.PublicKeys(signer), nil
}

func newRsyncRepository(ctx context.Context, profile rsyncRepositoryProfile, auth ssh.AuthMethod) (*rsyncRepository, error) {
	address := net.JoinHostPort(profile.Host, strconv.Itoa(int(profile.Port)))
	wire, err := (&net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, errors.Join(ErrRsyncRepository, err)
	}
	end := context.AfterFunc(ctx, func() { _ = wire.Close() })
	succeeded := false
	defer func() {
		if !succeeded {
			end()
			_ = wire.Close()
		}
	}()
	if err := wire.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return nil, err
	}
	config := &ssh.ClientConfig{User: profile.User, Auth: []ssh.AuthMethod{auth}, HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if subtle.ConstantTimeCompare([]byte(ssh.FingerprintSHA256(key)), []byte(profile.HostFingerprint)) != 1 {
			return ErrRsyncHostKey
		}
		return nil
	}}
	connection, channels, messages, err := ssh.NewClientConn(wire, address, config)
	if err != nil {
		return nil, errors.Join(ErrRsyncRepository, err)
	}
	client := ssh.NewClient(connection, channels, messages)
	if err := wire.SetDeadline(time.Time{}); err != nil {
		_ = client.Close()
		return nil, err
	}
	var limiter *rate.Limiter
	if profile.BandwidthKiBps != 0 {
		limiter = rate.NewLimiter(rate.Limit(float64(profile.BandwidthKiBps)*1024), sftpTransferChunk)
	}
	succeeded = true
	return &rsyncRepository{ctx: ctx, ssh: client, end: end, profile: profile, limiter: limiter}, nil
}

func (r *rsyncRepository) close() {
	r.end()
	_ = r.ssh.Close()
}

func (r *rsyncRepository) recipient() age.Recipient { return r.identity.Recipient() }

func (r *rsyncRepository) remotePath(name string) string {
	return path.Join(r.profile.RemotePath, name)
}

// SSH exec passes a command to a remote POSIX shell. Quote each argument before
// using it, including client-generated rsync options and the configured directory.
func rsyncShellCommand(args ...string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		quoted = append(quoted, "'"+strings.ReplaceAll(arg, "'", "'\"'\"'")+"'")
	}
	return strings.Join(quoted, " ")
}

type rsyncOutput struct{ bytes.Buffer }

func (b *rsyncOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 64<<10 {
		return 0, ErrRsyncRepository
	}
	return b.Buffer.Write(p)
}

func (r *rsyncRepository) command(args ...string) (string, error) {
	session, err := r.ssh.NewSession()
	if err != nil {
		return "", errors.Join(ErrRsyncRepository, err)
	}
	defer session.Close()
	ctx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer stop()
	var output rsyncOutput
	session.Stdout = &output
	session.Stderr = io.Discard
	err = session.Run(rsyncShellCommand(args...))
	return strings.TrimSpace(output.String()), err
}

func (r *rsyncRepository) checkDestination() error {
	if _, err := r.command("test", "-d", r.profile.RemotePath); err != nil {
		return errors.Join(ErrRsyncRepository, err)
	}
	return nil
}

type rsyncWire struct {
	io.Reader
	input   io.WriteCloser
	session *ssh.Session
	ctx     context.Context
	limiter *rate.Limiter
}

func (w *rsyncWire) Read(p []byte) (int, error) {
	if w.limiter != nil && len(p) > sftpTransferChunk {
		p = p[:sftpTransferChunk]
	}
	n, err := w.Reader.Read(p)
	if w.limiter != nil && n > 0 {
		if waitErr := w.limiter.WaitN(w.ctx, n); waitErr != nil {
			return 0, waitErr
		}
	}
	return n, err
}

func (w *rsyncWire) Write(p []byte) (int, error) {
	if w.limiter == nil {
		return w.input.Write(p)
	}
	sent := 0
	for len(p) > 0 {
		chunk := p[:min(len(p), sftpTransferChunk)]
		if err := w.limiter.WaitN(w.ctx, len(chunk)); err != nil {
			return sent, err
		}
		n, err := w.input.Write(chunk)
		sent += n
		p = p[n:]
		if err != nil {
			return sent, err
		}
		if n != len(chunk) {
			return sent, io.ErrShortWrite
		}
	}
	return sent, nil
}

func (w *rsyncWire) Close() error { return w.session.Close() }

func (r *rsyncRepository) transfer(send bool, remote, local string, maximumBytes int64) error {
	options := []rsyncclient.Option{rsyncclient.DontRestrict()}
	if send {
		options = append(options, rsyncclient.WithSender())
	}
	client, err := rsyncclient.New([]string{}, options...)
	if err != nil {
		return errors.Join(ErrRsyncRepository, err)
	}
	session, err := r.ssh.NewSession()
	if err != nil {
		return errors.Join(ErrRsyncRepository, err)
	}
	defer session.Close()
	session.Stderr = io.Discard
	input, err := session.StdinPipe()
	if err != nil {
		return errors.Join(ErrRsyncRepository, err)
	}
	output, err := session.StdoutPipe()
	if err != nil {
		return errors.Join(ErrRsyncRepository, err)
	}
	arguments := append([]string{"rsync"}, client.ServerCommandOptions(remote)...)
	if err := session.Start(rsyncShellCommand(arguments...)); err != nil {
		return errors.Join(ErrRsyncRepository, err)
	}
	wire := &rsyncWire{Reader: io.LimitReader(output, maximumBytes+rsyncProtocolAllowance), input: input, session: session, ctx: r.ctx, limiter: r.limiter}
	if _, err := client.Run(r.ctx, wire, []string{local}); err != nil {
		return errors.Join(ErrRsyncRepository, err)
	}
	_ = input.Close()
	if err := session.Wait(); err != nil {
		return errors.Join(ErrRsyncRepository, err)
	}
	return nil
}

func (r *rsyncRepository) download(name string, maxBytes int64, consume func(*os.File) error) error {
	remote := r.remotePath(name)
	if _, err := r.command("test", "-f", remote); err != nil {
		var failure *ssh.ExitError
		if errors.As(err, &failure) && failure.ExitStatus() == 1 {
			return os.ErrNotExist
		}
		return errors.Join(ErrRsyncRepository, err)
	}
	if _, err := r.command("test", "!", "-L", remote); err != nil {
		return errors.Join(ErrRsyncRepository, err)
	}
	value, err := r.command("stat", "-c", "%s", "--", remote)
	size, sizeErr := strconv.ParseInt(value, 10, 64)
	if err != nil || sizeErr != nil || size <= 0 || size > maxBytes {
		return errors.Join(ErrRsyncRepository, err, sizeErr)
	}
	work, err := os.MkdirTemp("", ".bbhyper-rsync-read-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	var storage unix.Statfs_t
	if err := unix.Statfs(work, &storage); err != nil {
		return err
	}
	if uint64(size)+rsyncProtocolAllowance > storage.Bavail*uint64(storage.Bsize) {
		return ErrRepositoryCapacity
	}
	if err := r.transfer(false, remote, work, size); err != nil {
		return err
	}
	root, err := os.OpenRoot(work)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		return errors.Join(ErrRsyncRepository, err)
	}
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	return consume(file)
}

func (r *rsyncRepository) verifyBytes(name string, want []byte) error {
	return r.download(name, int64(len(want)), func(file *os.File) error {
		actual, err := io.ReadAll(file)
		if err != nil {
			return err
		}
		if !bytes.Equal(actual, want) {
			return ErrIntegrity
		}
		return nil
	})
}

func (r *rsyncRepository) readPoint(name string, input VerificationRequest, stage *Stage) (Manifest, error) {
	var manifest Manifest
	err := r.download(name, int64(maximumRepositoryCapacity), func(file *os.File) error {
		var err error
		manifest, err = readOffsiteArchive(r.ctx, file, r.identity, input.PointID, input.ManifestSHA256, stage)
		return err
	})
	return manifest, err
}

func rsyncStagingName() string {
	var nonce [16]byte
	rand.Read(nonce[:])
	return fmt.Sprintf("%s%x", rsyncTempPrefix, nonce)
}

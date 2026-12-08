package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"golang.org/x/sys/unix"
)

func TestRsyncConnection(ctx context.Context, request RsyncConnectionRequest) (RsyncRepositoryCheck, error) {
	if request.ProbeHostKey {
		return probeBackupSSHHostKey(ctx, SFTPConnectionRequest(request))
	}
	if !request.Valid() {
		return RsyncRepositoryCheck{}, ErrRsyncRepository
	}
	work, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	remote, err := newRsyncForSetup(work, request, rsyncSetupProfile(request))
	if err != nil {
		return RsyncRepositoryCheck{}, err
	}
	defer remote.close()
	return remote.testSetup()
}

func RegisterRsyncRepository(ctx context.Context, request RsyncRegistrationRequest) (RsyncRepositoryCheck, error) {
	return registerRsyncRepository(ctx, ManagedRepositoriesDir, request)
}

func rsyncSetupProfile(request RsyncConnectionRequest) rsyncRepositoryProfile {
	return rsyncRepositoryProfile{ID: request.RepositoryID, Host: request.Host, Port: request.Port, User: request.User,
		RemotePath: request.RemotePath, HostFingerprint: request.HostFingerprint, BandwidthKiBps: request.BandwidthKiBps}
}

func newRsyncForSetup(ctx context.Context, request RsyncConnectionRequest, profile rsyncRepositoryProfile) (*rsyncRepository, error) {
	value := request.Password
	if request.PrivateKey != "" {
		value = request.PrivateKey
	}
	raw := []byte(value)
	defer clear(raw)
	auth, err := rsyncSSHAuth(raw, request.PrivateKey != "")
	if err != nil {
		return nil, err
	}
	return newRsyncRepository(ctx, profile, auth)
}

func registerRsyncRepository(ctx context.Context, config string, request RsyncRegistrationRequest) (RsyncRepositoryCheck, error) {
	if !request.Valid() {
		return RsyncRepositoryCheck{}, ErrRsyncRepository
	}
	identity, err := age.ParseX25519Identity(strings.TrimSpace(request.RecoveryIdentity))
	if err != nil {
		return RsyncRepositoryCheck{}, ErrManagedRepository
	}
	secret := []byte(identity.String() + "\n")
	defer clear(secret)
	base := filepath.Join(config, "."+request.RepositoryID)
	profile := rsyncSetupProfile(request.RsyncConnectionRequest)
	profile.Name, profile.IdentityFile = request.Name, base+".rsync-age"
	authPath, value := base+".rsync-password", request.Password
	if request.PrivateKey != "" {
		authPath, value = base+".rsync-ssh", request.PrivateKey
		profile.SSHKeyFile = authPath
	} else {
		profile.PasswordFile = authPath
	}
	credentials := []byte(value)
	defer clear(credentials)
	work, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	remote, err := newRsyncForSetup(work, request.RsyncConnectionRequest, profile)
	if err != nil {
		return RsyncRepositoryCheck{}, err
	}
	defer remote.close()
	check, err := remote.testSetup()
	if err != nil {
		return check, err
	}
	if err := os.MkdirAll(config, 0700); err != nil {
		return check, err
	}
	registry, err := openDirectory(config)
	if err != nil {
		return check, err
	}
	defer registry.Close()
	if err := tryBackupLock(registry.dir, unix.LOCK_EX); err != nil {
		return check, err
	}
	if err := checkRepositoryIDAvailable(registry.root, profile.ID, rsyncProfileSuffix); err != nil {
		return check, err
	}
	previous, err := loadRsyncProfile(registry.root, profile.ID)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return check, err
	}
	if err == nil && previous != profile {
		return check, ErrManagedRepository
	}
	if err := saveSetupSecret(registry, authPath, credentials); err != nil {
		return check, err
	}
	if err := saveSetupSecret(registry, profile.IdentityFile, secret); err != nil {
		return check, err
	}
	if err := remote.checkMarker(true); err != nil {
		return check, err
	}
	raw, err := json.Marshal(profile)
	if err != nil {
		return check, err
	}
	return check, publishMatchingMetadata(registry, profile.ID+rsyncProfileSuffix, raw)
}

func (r *rsyncRepository) ensureUnclaimed() error {
	output, err := r.command("find", r.profile.RemotePath, "-mindepth", "1", "-maxdepth", "1", "!", "-name", rsyncTempPrefix+"*", "-print", "-quit")
	if err != nil || output != "" {
		return errors.Join(ErrRsyncRepository, err)
	}
	return nil
}

func (r *rsyncRepository) checkMarker(create bool) error {
	want := []byte(r.profile.ID + "\n")
	err := r.verifyBytes(rsyncRepositoryMarker, want)
	if !create || !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := r.ensureUnclaimed(); err != nil {
		return err
	}
	staging := rsyncStagingName()
	defer func() { _ = r.removeStaging(staging) }()
	if err := r.sendBytes(staging, want); err != nil {
		return err
	}
	if err := r.verifyBytes(staging, want); err != nil {
		return err
	}
	if err := r.promote(staging, rsyncRepositoryMarker); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return r.verifyBytes(rsyncRepositoryMarker, want)
}

func (r *rsyncRepository) available() *uint64 {
	space, err := r.command("df", "-kP", "--", r.profile.RemotePath)
	last := strings.LastIndex(space, "\n")
	if err != nil || last < 0 {
		return nil
	}
	fields := strings.Fields(space[last+1:])
	if len(fields) < 6 {
		return nil
	}
	kib, err := strconv.ParseUint(fields[3], 10, 54)
	if err != nil {
		return nil
	}
	bytes := kib * 1024
	return &bytes
}

func (r *rsyncRepository) testSetup() (check RsyncRepositoryCheck, failure error) {
	if err := r.checkDestination(); err != nil {
		return check, err
	}
	if err := r.checkMarker(false); errors.Is(err, os.ErrNotExist) {
		if err := r.ensureUnclaimed(); err != nil {
			return check, err
		}
	} else if err != nil {
		return check, err
	}
	first, second, target := rsyncStagingName(), rsyncStagingName(), rsyncStagingName()
	defer func() {
		if err := r.removeStaging(first, second, target); err != nil {
			check = RsyncRepositoryCheck{}
			failure = errors.Join(failure, err)
		}
	}()
	var probe [16]byte
	rand.Read(probe[:])
	if err := r.sendBytes(first, probe[:]); err != nil {
		return check, err
	}
	if err := r.verifyBytes(first, probe[:]); err != nil {
		return check, err
	}
	if err := r.promote(first, target); err != nil {
		return check, err
	}
	if err := r.sendBytes(second, []byte("second probe")); err != nil {
		return check, err
	}
	if err := r.promote(second, target); !errors.Is(err, os.ErrExist) {
		return check, errors.Join(ErrRsyncPublication, err)
	}
	if err := r.verifyBytes(target, probe[:]); err != nil {
		return check, err
	}
	return RsyncRepositoryCheck{Ready: true, ProbeCleaned: true, AvailableBytes: r.available()}, nil
}

func (r *rsyncRepository) sendBytes(name string, data []byte) error {
	return r.send(name, uint64(len(data)), func(output io.Writer) error {
		_, err := io.Copy(output, bytes.NewReader(data))
		return err
	})
}

func (r *rsyncRepository) send(name string, maximumBytes uint64, write func(io.Writer) error) error {
	work, err := os.MkdirTemp("", ".bbhyper-rsync-write-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	file, err := os.OpenFile(filepath.Join(work, "archive"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	writer := &rsyncArchiveWriter{file: file, remaining: maximumBytes}
	if err := errors.Join(write(writer), file.Close()); err != nil {
		return err
	}
	return r.transfer(true, r.remotePath(name), file.Name(), int64(maximumBytes-writer.remaining))
}

type rsyncArchiveWriter struct {
	file      io.Writer
	remaining uint64
}

func (w *rsyncArchiveWriter) Write(data []byte) (int, error) {
	if uint64(len(data)) > w.remaining {
		return 0, ErrRsyncPublication
	}
	n, err := w.file.Write(data)
	w.remaining -= uint64(n)
	return n, err
}

func (r *rsyncRepository) removeStaging(names ...string) error {
	args := []string{"rm", "-f", "--"}
	for _, name := range names {
		args = append(args, r.remotePath(name))
	}
	if _, err := r.command(args...); err != nil {
		return errors.Join(ErrRsyncPublication, err)
	}
	return nil
}

func (r *rsyncRepository) promote(source, destination string) error {
	from, to := r.remotePath(source), r.remotePath(destination)
	if _, err := r.command("sync", "-d", "--", from); err != nil {
		return errors.Join(ErrRsyncPublication, err)
	}
	if _, err := r.command("ln", "-T", "--", from, to); err != nil {
		if _, existsErr := r.command("test", "-e", to); existsErr == nil {
			return os.ErrExist
		}
		return errors.Join(ErrRsyncPublication, err)
	}
	if _, err := r.command("sync", "-f", "--", r.profile.RemotePath); err != nil {
		return errors.Join(ErrRsyncPublication, err)
	}
	return nil
}

func (r *rsyncRepository) publish(name, _ string, maximumBytes uint64, write func(io.Writer) error, verify func(string) error) error {
	staging := rsyncStagingName()
	defer func() { _ = r.removeStaging(staging) }()
	if err := r.send(staging, maximumBytes, write); err != nil {
		return err
	}
	if err := verify(staging); err != nil {
		return err
	}
	return r.promote(staging, name)
}

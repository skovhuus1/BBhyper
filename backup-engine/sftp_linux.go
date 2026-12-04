package backup

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
	"golang.org/x/time/rate"
)

const sftpProfileSuffix = ".sftp.json"
const sftpRepositoryMarker = ".bbhyper-sftp-v1"

type sftpRepositoryProfile struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Host            string `json:"host"`
	Port            uint16 `json:"port"`
	User            string `json:"user"`
	RemotePath      string `json:"remotePath"`
	HostFingerprint string `json:"hostFingerprint"`
	SSHKeyFile      string `json:"sshKeyFile,omitempty"`
	PasswordFile    string `json:"passwordFile,omitempty"`
	IdentityFile    string `json:"identityFile"`
	BandwidthKiBps  uint32 `json:"bandwidthKiBps,omitempty"`
}

func (p sftpRepositoryProfile) valid() bool {
	secretPath := func(path string) bool {
		return len(path) <= 4096 && filepath.IsAbs(path) && filepath.Clean(path) == path
	}
	location := SFTPConnectionRequest{RepositoryID: p.ID, Host: p.Host, Port: p.Port, User: p.User,
		RemotePath: p.RemotePath, HostFingerprint: p.HostFingerprint}
	return location.validLocation() && validRepositoryName(p.Name) &&
		secretPath(p.IdentityFile) &&
		((secretPath(p.SSHKeyFile) && p.PasswordFile == "") || (secretPath(p.PasswordFile) && p.SSHKeyFile == ""))
}

func readSFTPProfile(raw []byte) (sftpRepositoryProfile, error) {
	var profile sftpRepositoryProfile
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&profile) != nil || decoder.Decode(new(any)) != io.EOF || !profile.valid() {
		return sftpRepositoryProfile{}, ErrSFTPRepository
	}
	return profile, nil
}

func loadSFTPProfile(root *os.Root, id string) (sftpRepositoryProfile, error) {
	if !ValidID(id) {
		return sftpRepositoryProfile{}, ErrSFTPRepository
	}
	raw, err := readMetadata(root, id+sftpProfileSuffix, 24<<10)
	if err != nil {
		return sftpRepositoryProfile{}, err
	}
	profile, err := readSFTPProfile(raw)
	if err != nil || profile.ID != id {
		return sftpRepositoryProfile{}, ErrSFTPRepository
	}
	return profile, nil
}

type sftpRepository struct {
	client   *sftp.Client
	ssh      *ssh.Client
	ctx      context.Context
	cancel   func() bool
	profile  sftpRepositoryProfile
	identity *age.X25519Identity
	limiter  *rate.Limiter
}

func connectSFTPRepository(ctx context.Context, profile sftpRepositoryProfile) (*sftpRepository, error) {
	identity, err := readOffsiteIdentity(profile.IdentityFile)
	if err != nil {
		return nil, err
	}
	var auth ssh.AuthMethod
	if profile.SSHKeyFile != "" {
		raw, err := readPrivateConfig(profile.SSHKeyFile, 64<<10)
		if err != nil {
			return nil, fmt.Errorf("read SFTP authentication key: %w", err)
		}
		defer clear(raw)
		signer, err := ssh.ParsePrivateKey(raw)
		if err != nil {
			return nil, fmt.Errorf("parse SFTP authentication key: %w", err)
		}
		auth = ssh.PublicKeys(signer)
	} else {
		raw, err := readPrivateConfig(profile.PasswordFile, 4096)
		if err != nil {
			return nil, fmt.Errorf("read SFTP password: %w", err)
		}
		defer clear(raw)
		password := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
		if password == "" {
			return nil, errors.New("SFTP password file is empty")
		}
		auth = ssh.Password(password)
	}
	remote, err := newSFTPRepository(ctx, profile, auth)
	if err != nil {
		return nil, err
	}
	remote.identity = identity
	return remote, nil
}

func newSFTPRepository(ctx context.Context, profile sftpRepositoryProfile, auth ssh.AuthMethod) (*sftpRepository, error) {
	address := net.JoinHostPort(profile.Host, strconv.Itoa(int(profile.Port)))
	socket, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	closed := context.AfterFunc(ctx, func() { _ = socket.Close() })
	success := false
	defer func() {
		if !success {
			closed()
			_ = socket.Close()
		}
	}()
	if err := socket.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return nil, err
	}
	config := &ssh.ClientConfig{User: profile.User, Auth: []ssh.AuthMethod{auth},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if subtle.ConstantTimeCompare([]byte(ssh.FingerprintSHA256(key)), []byte(profile.HostFingerprint)) != 1 {
				return ErrSFTPHostKey
			}
			return nil
		}}
	connection, channels, messages, err := ssh.NewClientConn(socket, address, config)
	if err != nil {
		return nil, err
	}
	sshClient := ssh.NewClient(connection, channels, messages)
	client, err := sftp.NewClient(sshClient)
	if err != nil {
		_ = sshClient.Close()
		return nil, err
	}
	if err := socket.SetDeadline(time.Time{}); err != nil {
		_ = sshClient.Close()
		return nil, err
	}
	var limiter *rate.Limiter
	if profile.BandwidthKiBps != 0 {
		limiter = rate.NewLimiter(rate.Limit(float64(profile.BandwidthKiBps)*1024), sftpTransferChunk)
	}
	success = true
	return &sftpRepository{client: client, ssh: sshClient, ctx: ctx, cancel: closed, profile: profile, limiter: limiter}, nil
}

func (r *sftpRepository) close() {
	r.cancel()
	_ = r.ssh.Close()
	_ = r.client.Close()
}

func (r *sftpRepository) checkDestination() error {
	for _, extension := range []string{"hardlink@openssh.com", "fsync@openssh.com"} {
		if version, ok := r.client.HasExtension(extension); !ok || version != "1" {
			return ErrSFTPStorage
		}
	}
	return nil
}

func RegisterManagedSFTPRepository(ctx context.Context, filename string) error {
	raw, err := readPrivateConfig(filename, 24<<10)
	if err != nil {
		return err
	}
	profile, err := readSFTPProfile(raw)
	if err != nil {
		return err
	}
	return registerSFTPRepository(ctx, ManagedRepositoriesDir, profile)
}

func registerSFTPRepository(ctx context.Context, config string, profile sftpRepositoryProfile) error {
	if !profile.valid() {
		return ErrSFTPRepository
	}
	work, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	remote, err := connectSFTPRepository(work, profile)
	if err != nil {
		return err
	}
	defer remote.close()
	return publishSFTPRepository(config, profile, remote, nil)
}

func publishSFTPRepository(config string, profile sftpRepositoryProfile, remote *sftpRepository, save func(*Repository) error) error {
	if err := os.MkdirAll(config, 0700); err != nil {
		return err
	}
	registry, err := openDirectory(config)
	if err != nil {
		return err
	}
	defer registry.Close()
	if err := unix.Flock(int(registry.dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	if err := checkRepositoryIDAvailable(registry.root, profile.ID, sftpProfileSuffix); err != nil {
		return err
	}
	original, err := loadSFTPProfile(registry.root, profile.ID)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && original != profile {
		return ErrManagedRepository
	}
	if err := remote.checkDestination(); err != nil {
		return err
	}
	if err := remote.checkMarker(true); err != nil {
		return err
	}
	if save != nil {
		if err := save(registry); err != nil {
			return err
		}
	}
	data, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	return publishMatchingMetadata(registry, profile.ID+sftpProfileSuffix, data)
}

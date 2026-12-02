package backup

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"filippo.io/age"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
	"golang.org/x/time/rate"
)

const sftpProfileSuffix = ".sftp.json"
const sftpRepositoryMarker = ".bbhyper-sftp-v1"

var ErrSFTPHostKey = errors.New("SFTP server SSH fingerprint does not match")
var ErrSFTPStorage = errors.New("SFTP server must support hardlink and fsync extensions")
var ErrSFTPRepository = errors.New("invalid or uninitialized BBHyper SFTP repository")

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
	fingerprint, ok := strings.CutPrefix(p.HostFingerprint, "SHA256:")
	sum, err := base64.RawStdEncoding.Strict().DecodeString(fingerprint)
	secretPath := func(path string) bool {
		return len(path) <= 4096 && filepath.IsAbs(path) && filepath.Clean(path) == path
	}
	return ValidID(p.ID) && validRepositoryName(p.Name) && p.Port != 0 && p.Host != "" && len(p.Host) <= 253 &&
		(net.ParseIP(p.Host) != nil || !strings.ContainsAny(p.Host, ":/[]%")) &&
		strings.IndexFunc(p.Host, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0 &&
		p.User != "" && len(p.User) <= 255 && strings.IndexFunc(p.User, unicode.IsControl) < 0 &&
		path.IsAbs(p.RemotePath) && path.Clean(p.RemotePath) == p.RemotePath && len(p.RemotePath) <= 2048 &&
		strings.IndexFunc(p.RemotePath, unicode.IsControl) < 0 && ok && err == nil && len(sum) == 32 &&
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

func IsManagedSFTPRepository(id string) bool {
	root, err := os.OpenRoot(ManagedRepositoriesDir)
	if err != nil {
		return false
	}
	defer root.Close()
	_, err = loadSFTPProfile(root, id)
	return err == nil
}

func readSFTPSecret(filename string, maxSize int64) ([]byte, error) {
	if !filepath.IsAbs(filename) || filepath.Clean(filename) != filename {
		return nil, ErrSFTPRepository
	}
	root, err := os.OpenRoot(filepath.Dir(filename))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readMetadata(root, filepath.Base(filename), maxSize)
}

func GenerateSFTPRecoveryKey(filename string) (string, error) {
	if !filepath.IsAbs(filename) || filepath.Clean(filename) != filename {
		return "", ErrSFTPRepository
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(filepath.Dir(filename))
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := writeMetadata(root, filepath.Base(filename), []byte(identity.String()+"\n")); err != nil {
		return "", err
	}
	dir, err := root.Open(".")
	if err != nil {
		return "", err
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return "", err
	}
	return identity.Recipient().String(), nil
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
	secret, err := readSFTPSecret(profile.IdentityFile, 24<<10)
	if err != nil {
		return nil, fmt.Errorf("read backup recovery identity: %w", err)
	}
	identities, err := age.ParseIdentities(bytes.NewReader(secret))
	if err != nil || len(identities) != 1 {
		return nil, errors.New("provide a private file with one age X25519 recovery identity")
	}
	identity, ok := identities[0].(*age.X25519Identity)
	if !ok {
		return nil, errors.New("provide an age X25519 recovery identity")
	}
	var auth ssh.AuthMethod
	if profile.SSHKeyFile != "" {
		raw, err := readSFTPSecret(profile.SSHKeyFile, 64<<10)
		if err != nil {
			return nil, fmt.Errorf("read SFTP authentication key: %w", err)
		}
		signer, err := ssh.ParsePrivateKey(raw)
		if err != nil {
			return nil, fmt.Errorf("parse SFTP authentication key: %w", err)
		}
		auth = ssh.PublicKeys(signer)
	} else {
		raw, err := readSFTPSecret(profile.PasswordFile, 4096)
		if err != nil {
			return nil, fmt.Errorf("read SFTP password: %w", err)
		}
		password := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
		if password == "" {
			return nil, errors.New("SFTP password file is empty")
		}
		auth = ssh.Password(password)
	}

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
	return &sftpRepository{client: client, ssh: sshClient, ctx: ctx, cancel: closed, profile: profile, identity: identity, limiter: limiter}, nil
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
	raw, err := readSFTPSecret(filename, 24<<10)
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
	if _, err := registry.root.Lstat(profile.ID + ".json"); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return ErrManagedRepository
		}
		return err
	}
	original, err := loadSFTPProfile(registry.root, profile.ID)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && original != profile {
		return ErrManagedRepository
	}
	work, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	remote, err := connectSFTPRepository(work, profile)
	if err != nil {
		return err
	}
	defer remote.close()
	if err := remote.checkDestination(); err != nil {
		return err
	}
	if err := remote.checkMarker(true); err != nil {
		return err
	}
	data, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	return publishMatchingMetadata(registry, profile.ID+sftpProfileSuffix, data)
}

package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
	"golang.org/x/crypto/ssh"
)

func TestSFTPConnection(ctx context.Context, input SFTPConnectionRequest) (SFTPRepositoryCheck, error) {
	if input.ProbeHostKey {
		return probeBackupSSHHostKey(ctx, input)
	}
	work, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	remote, err := connectSFTPSetup(work, input)
	if err != nil {
		return SFTPRepositoryCheck{}, err
	}
	defer remote.close()
	return remote.testSetup()
}

func RegisterSFTPRepository(ctx context.Context, input SFTPRegistrationRequest) (SFTPRepositoryCheck, error) {
	return registerSFTPSetup(ctx, ManagedRepositoriesDir, input)
}

func registerSFTPSetup(ctx context.Context, config string, input SFTPRegistrationRequest) (SFTPRepositoryCheck, error) {
	if !input.Valid() {
		return SFTPRepositoryCheck{}, ErrSFTPRepository
	}
	identity, err := age.ParseX25519Identity(strings.TrimSpace(input.RecoveryIdentity))
	if err != nil {
		return SFTPRepositoryCheck{}, errors.New("provide an age X25519 recovery identity")
	}
	work, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	remote, err := connectSFTPSetup(work, input.SFTPConnectionRequest)
	if err != nil {
		return SFTPRepositoryCheck{}, err
	}
	defer remote.close()
	result, err := remote.testSetup()
	if err != nil {
		return result, err
	}
	profile := remote.profile
	profile.Name = input.Name
	fileBase := filepath.Join(config, "."+profile.ID)
	profile.IdentityFile = fileBase + ".sftp-age"
	authFile, authMaterial := fileBase+".sftp-auth", input.Password
	if input.PrivateKey != "" {
		profile.SSHKeyFile, authMaterial = authFile, input.PrivateKey
	} else {
		profile.PasswordFile = authFile
	}
	auth := []byte(authMaterial)
	secret := []byte(identity.String() + "\n")
	defer clear(auth)
	defer clear(secret)
	if err := publishSFTPRepository(config, profile, remote, func(registry *Repository) error {
		if err := saveSetupSecret(registry, authFile, auth); err != nil {
			return err
		}
		return saveSetupSecret(registry, profile.IdentityFile, secret)
	}); err != nil {
		return SFTPRepositoryCheck{}, err
	}
	return result, nil
}

func connectSFTPSetup(ctx context.Context, input SFTPConnectionRequest) (*sftpRepository, error) {
	if !input.Valid() {
		return nil, ErrSFTPRepository
	}
	profile := sftpRepositoryProfile{ID: input.RepositoryID, Host: input.Host, Port: input.Port, User: input.User,
		RemotePath: input.RemotePath, HostFingerprint: input.HostFingerprint, BandwidthKiBps: input.BandwidthKiBps}
	if input.Password != "" {
		return newSFTPRepository(ctx, profile, ssh.Password(input.Password))
	}
	raw := []byte(input.PrivateKey)
	defer clear(raw)
	key, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, ErrSFTPRepository
	}
	return newSFTPRepository(ctx, profile, ssh.PublicKeys(key))
}

func (r *sftpRepository) testSetup() (SFTPRepositoryCheck, error) {
	if err := r.checkDestination(); err != nil {
		return SFTPRepositoryCheck{}, err
	}
	if err := r.checkMarker(false); errors.Is(err, os.ErrNotExist) {
		entries, err := r.client.ReadDirContext(r.ctx, r.profile.RemotePath)
		if err != nil {
			return SFTPRepositoryCheck{}, err
		}
		for _, entry := range entries {
			if point, ok := strings.CutSuffix(entry.Name(), ".bbh.age"); ok && ValidID(point) {
				return SFTPRepositoryCheck{}, ErrSFTPRepository
			}
		}
	} else if err != nil {
		return SFTPRepositoryCheck{}, err
	}
	var probe [16]byte
	rand.Read(probe[:])
	name := fmt.Sprintf(".bbhyper-probe-%x", probe)
	verify := func(fileName string) error {
		file, err := r.openFile(fileName)
		if err != nil {
			return err
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, int64(len(probe)+1)))
		if err != nil || !bytes.Equal(data, probe[:]) {
			return errors.Join(ErrIntegrity, err)
		}
		return nil
	}
	if err := r.publish(name, "", 0, func(output io.Writer) error { _, err := output.Write(probe[:]); return err }, verify); err != nil {
		return SFTPRepositoryCheck{}, err
	}
	readErr := verify(name)
	removeErr := r.client.Remove(path.Join(r.profile.RemotePath, name))
	if readErr != nil {
		return SFTPRepositoryCheck{}, readErr
	}
	result := SFTPRepositoryCheck{Ready: true, ProbeCleaned: removeErr == nil}
	if stat, err := r.client.StatVFS(r.profile.RemotePath); err == nil && stat.Frsize != 0 && stat.Bavail <= math.MaxUint64/stat.Frsize {
		available := stat.Bavail * stat.Frsize
		result.AvailableBytes = &available
	}
	return result, nil
}

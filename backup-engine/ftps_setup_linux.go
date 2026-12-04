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
	"strings"
	"time"

	"filippo.io/age"
	"golang.org/x/sys/unix"
)

func TestFTPSConnection(ctx context.Context, request FTPSConnectionRequest) (FTPSRepositoryCheck, error) {
	if !request.Valid() {
		return FTPSRepositoryCheck{}, ErrFTPSRepository
	}
	work, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	profile := ftpsRepositoryProfile{ID: request.RepositoryID, FTPSLocation: request.FTPSLocation}
	remote, err := newFTPSRepository(work, profile, ftpsCredentials{Username: request.Username, Password: request.Password}, []byte(request.CertificateAuthority))
	if err != nil {
		return FTPSRepositoryCheck{}, err
	}
	defer remote.close()
	return remote.testSetup()
}

func RegisterFTPSRepository(ctx context.Context, request FTPSRegistrationRequest) (FTPSRepositoryCheck, error) {
	return registerFTPSRepository(ctx, ManagedRepositoriesDir, request)
}

func registerFTPSRepository(ctx context.Context, config string, request FTPSRegistrationRequest) (FTPSRepositoryCheck, error) {
	if !request.Valid() {
		return FTPSRepositoryCheck{}, ErrFTPSRepository
	}
	identity, err := age.ParseX25519Identity(strings.TrimSpace(request.RecoveryIdentity))
	if err != nil {
		return FTPSRepositoryCheck{}, ErrManagedRepository
	}
	login := ftpsCredentials{Username: request.Username, Password: request.Password}
	credentials, err := json.Marshal(login)
	if err != nil {
		return FTPSRepositoryCheck{}, err
	}
	defer clear(credentials)
	secret := []byte(identity.String() + "\n")
	defer clear(secret)
	base := filepath.Join(config, "."+request.RepositoryID)
	profile := ftpsRepositoryProfile{ID: request.RepositoryID, Name: request.Name, FTPSLocation: request.FTPSLocation,
		CredentialsFile: base + ".ftps-auth", IdentityFile: base + ".ftps-age"}
	pem := []byte(request.CertificateAuthority)
	if len(pem) != 0 {
		profile.CAFile = base + ".ftps-ca"
	}
	work, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	remote, err := newFTPSRepository(work, profile, login, pem)
	if err != nil {
		return FTPSRepositoryCheck{}, err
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
	if err := checkRepositoryIDAvailable(registry.root, profile.ID, ftpsProfileSuffix); err != nil {
		return check, err
	}
	previous, err := loadFTPSProfile(registry.root, profile.ID)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return check, err
	}
	if err == nil && previous != profile {
		return check, ErrManagedRepository
	}
	for _, file := range []struct {
		path string
		data []byte
	}{
		{profile.CredentialsFile, credentials}, {profile.IdentityFile, secret}, {profile.CAFile, pem},
	} {
		if file.path != "" {
			if err := saveSetupSecret(registry, file.path, file.data); err != nil {
				return check, err
			}
		}
	}
	if err := remote.checkMarker(true); err != nil {
		return check, err
	}
	raw, err := json.Marshal(profile)
	if err != nil {
		return check, err
	}
	return check, publishMatchingMetadata(registry, profile.ID+ftpsProfileSuffix, raw)
}

func (r *ftpsRepository) testSetup() (check FTPSRepositoryCheck, failure error) {
	if err := r.checkMarker(false); errors.Is(err, os.ErrNotExist) {
		if err := r.ensureUnclaimed(); err != nil {
			return check, err
		}
	} else if err != nil {
		return check, err
	}
	first, second, target := ftpsStagingName(), ftpsStagingName(), ftpsStagingName()
	defer func() {
		if err := r.cleanup(first, second, target); err != nil {
			check = FTPSRepositoryCheck{}
			failure = errors.Join(failure, ErrFTPSPublication, err)
		}
	}()
	var probe [16]byte
	rand.Read(probe[:])
	if err := r.connection.Stor(first, bytes.NewReader(probe[:])); err != nil {
		return check, errors.Join(ErrFTPSPublication, err)
	}
	if err := r.verifyBytes(first, probe[:]); err != nil {
		return check, errors.Join(ErrFTPSPublication, err)
	}
	if err := r.rename(first, target); err != nil {
		return check, errors.Join(ErrFTPSPublication, err)
	}
	if err := r.connection.Stor(second, strings.NewReader("second probe")); err != nil {
		return check, errors.Join(ErrFTPSPublication, err)
	}
	if err := r.rename(second, target); !errors.Is(err, os.ErrExist) {
		return check, errors.Join(ErrFTPSPublication, err)
	}
	if err := r.verifyBytes(target, probe[:]); err != nil {
		return check, errors.Join(ErrFTPSPublication, err)
	}
	return FTPSRepositoryCheck{Ready: true, ProbeCleaned: true}, nil
}

func (r *ftpsRepository) publish(name, _ string, maximumBytes uint64, write func(io.Writer) error, verify func(string) error) error {
	staging := ftpsStagingName()
	defer func() { _ = r.cleanup(staging) }()
	reader, writer := io.Pipe()
	result := make(chan error, 1)
	go func() {
		err := r.connection.Stor(staging, reader)
		_ = reader.CloseWithError(err)
		result <- err
	}()
	err := write(&ftpsArchiveWriter{writer: writer, remaining: maximumBytes})
	_ = writer.CloseWithError(err)
	if err := errors.Join(err, <-result); err != nil {
		return errors.Join(ErrFTPSPublication, err)
	}
	if err := verify(staging); err != nil {
		return err
	}
	return r.rename(staging, name)
}

type ftpsArchiveWriter struct {
	writer    io.Writer
	remaining uint64
}

func (w *ftpsArchiveWriter) Write(data []byte) (int, error) {
	if uint64(len(data)) > w.remaining {
		return 0, ErrFTPSPublication
	}
	n, err := w.writer.Write(data)
	w.remaining -= uint64(n)
	return n, err
}

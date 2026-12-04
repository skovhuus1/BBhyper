package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
)

func RegisterS3Repository(ctx context.Context, input S3RegistrationRequest) (S3RepositoryCheck, error) {
	return registerS3RepositoryFromRequest(ctx, ManagedRepositoriesDir, input)
}

func registerS3RepositoryFromRequest(ctx context.Context, config string, input S3RegistrationRequest) (S3RepositoryCheck, error) {
	if !input.Valid() {
		return S3RepositoryCheck{}, ErrS3Repository
	}
	identity, err := age.ParseX25519Identity(strings.TrimSpace(input.RecoveryIdentity))
	if err != nil {
		return S3RepositoryCheck{}, errors.New("provide an age X25519 recovery identity")
	}
	credentials, err := json.Marshal(input.S3Credentials)
	if err != nil {
		return S3RepositoryCheck{}, err
	}
	defer clear(credentials)
	secret := []byte(identity.String() + "\n")
	defer clear(secret)
	pem := []byte(input.CertificateAuthority)
	profile := s3RepositoryProfile{ID: input.RepositoryID, Name: input.Name, Endpoint: input.Endpoint, Bucket: input.Bucket,
		Region: input.Region, Prefix: input.Prefix, ImmutableDays: input.ImmutableDays, CredentialsFile: filepath.Join(config, "."+input.RepositoryID+".s3-key"),
		IdentityFile: filepath.Join(config, "."+input.RepositoryID+".s3-age")}
	if len(pem) != 0 {
		profile.CAFile = filepath.Join(config, "."+input.RepositoryID+".s3-ca")
	}
	work, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	remote, err := newS3Repository(work, profile, s3AWSCredentials(input.S3Credentials), pem)
	if err != nil {
		return S3RepositoryCheck{}, err
	}
	defer remote.close()
	return registerS3Repository(config, profile, remote, func(registry *Repository) error {
		if err := saveSetupSecret(registry, profile.CredentialsFile, credentials); err != nil {
			return err
		}
		if err := saveSetupSecret(registry, profile.IdentityFile, secret); err != nil {
			return err
		}
		if len(pem) != 0 {
			return saveSetupSecret(registry, profile.CAFile, pem)
		}
		return nil
	})
}

func saveSetupSecret(registry *Repository, path string, data []byte) error {
	name := filepath.Base(path)
	err := publishMetadata(registry.dir, name, data)
	if !errors.Is(err, os.ErrExist) {
		return err
	}
	saved, err := readMetadata(registry.root, name, int64(len(data)))
	if err != nil {
		return err
	}
	defer clear(saved)
	if !bytes.Equal(saved, data) {
		return ErrManagedRepository
	}
	return registry.dir.Sync()
}

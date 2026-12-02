package backup

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"filippo.io/age"
)

func readPrivateConfig(filename string, maxSize int64) ([]byte, error) {
	if !validConfigPath(filename) {
		return nil, ErrRepository
	}
	root, err := os.OpenRoot(filepath.Dir(filename))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readMetadata(root, filepath.Base(filename), maxSize)
}

func GenerateOffsiteRecoveryKey(filename string) (string, error) {
	if !validConfigPath(filename) {
		return "", ErrRepository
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

func readOffsiteIdentity(filename string) (*age.X25519Identity, error) {
	secret, err := readPrivateConfig(filename, 24<<10)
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
	return identity, nil
}

func validConfigPath(path string) bool {
	return len(path) <= 4096 && filepath.IsAbs(path) && filepath.Clean(path) == path &&
		strings.IndexFunc(path, unicode.IsControl) < 0
}

package update

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

func ParsePublicKey(data []byte) (ed25519.PublicKey, error) {
	block, remaining := pem.Decode(data)
	if block == nil || block.Type != "PUBLIC KEY" || len(bytes.TrimSpace(remaining)) != 0 {
		return nil, errors.New("invalid release key PEM")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	public, ok := key.(ed25519.PublicKey)
	if err != nil || !ok {
		return nil, errors.New("the public key must be Ed25519")
	}
	return public, nil
}

func LoadPublicKeys(directory string) ([]ed25519.PublicKey, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readPublicKeys(root)
}

func readPublicKeys(root *os.Root) ([]ed25519.PublicKey, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	var keys []ed25519.PublicKey
	for _, entry := range entries {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".pem" {
			continue
		}
		data, err := readMetadata(root, entry.Name(), 16*1024)
		if err != nil {
			return nil, err
		}
		key, err := ParsePublicKey(data)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil, errors.New("no trusted release signing keys were found")
	}
	return keys, nil
}

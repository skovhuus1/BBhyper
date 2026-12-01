package update

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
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

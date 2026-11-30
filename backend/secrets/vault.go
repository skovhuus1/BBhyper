package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

const formatVersion = 1

type Vault struct {
	aead cipher.AEAD
}

func New(key []byte) (*Vault, error) {
	if len(key) != 32 {
		return nil, errors.New("the master key must contain exactly 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Vault{aead: aead}, nil
}

func (v *Vault) Seal(recordID string, plaintext []byte) ([]byte, error) {
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generate secret nonce: %w", err)
	}
	prefix := append([]byte{formatVersion}, nonce...)
	return v.aead.Seal(prefix, nonce, plaintext, []byte(recordID)), nil
}

func (v *Vault) Open(recordID string, ciphertext []byte) ([]byte, error) {
	header := 1 + v.aead.NonceSize()
	if len(ciphertext) < header+v.aead.Overhead() || ciphertext[0] != formatVersion {
		return nil, errors.New("invalid encrypted secret format")
	}
	plaintext, err := v.aead.Open(nil, ciphertext[1:header], ciphertext[header:], []byte(recordID))
	if err != nil {
		return nil, errors.New("could not authenticate encrypted secret")
	}
	return plaintext, nil
}

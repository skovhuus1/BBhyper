package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
)

const formatVersion = 1

type Vault struct {
	aead          cipher.AEAD
	ubuntuSaltKey [sha256.Size]byte
	quorumJobKey  [sha256.Size]byte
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
	derive := hmac.New(sha256.New, key)
	_, _ = derive.Write([]byte("bbhyper/ubuntu/password-salt/v1"))
	vault := &Vault{aead: aead}
	copy(vault.ubuntuSaltKey[:], derive.Sum(nil))
	derive.Reset()
	_, _ = derive.Write([]byte("bbhyper/quorum/provision-job/v1"))
	copy(vault.quorumJobKey[:], derive.Sum(nil))
	return vault, nil
}

// QuorumJobFingerprint preserves idempotency after the credentials are purged.
func (v *Vault) QuorumJobFingerprint(jobID string, private []byte) [sha256.Size]byte {
	tag := hmac.New(sha256.New, v.quorumJobKey[:])
	_, _ = tag.Write([]byte(jobID))
	_, _ = tag.Write(private)
	return [sha256.Size]byte(tag.Sum(nil))
}

// UbuntuPasswordSalt gives each operation a stable, unpredictable crypt salt.
func (v *Vault) UbuntuPasswordSalt(jobID string) string {
	tag := hmac.New(sha256.New, v.ubuntuSaltKey[:])
	_, _ = tag.Write([]byte(jobID))
	encoding := base64.NewEncoding("./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
	return encoding.EncodeToString(tag.Sum(nil)[:12])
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

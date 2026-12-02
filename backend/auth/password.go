package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	passwordMemoryKiB = 64 * 1024
	passwordPasses    = 3
	passwordThreads   = 2
	passwordSaltBytes = 16
	passwordKeyBytes  = 32
)

func hashPassword(password string) (string, error) {
	if len(password) > 512 || !utf8.ValidString(password) || utf8.RuneCountInString(password) < 8 {
		return "", errors.New("password must have at least eight characters and at most 512 bytes")
	}
	salt := make([]byte, passwordSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	digest := argon2.IDKey([]byte(password), salt, passwordPasses, passwordMemoryKiB, passwordThreads, passwordKeyBytes)
	encoding := base64.RawStdEncoding
	return "argon2id-v1$" + encoding.EncodeToString(salt) + "$" + encoding.EncodeToString(digest), nil
}

func verifyPassword(password, hash string) bool {
	if len(password) > 512 {
		return false
	}
	salt, expected, valid := passwordDigest(hash)
	if !valid {
		return false
	}
	digest := argon2.IDKey([]byte(password), salt, passwordPasses, passwordMemoryKiB, passwordThreads, passwordKeyBytes)
	return subtle.ConstantTimeCompare(digest, expected) == 1
}

func passwordDigest(hash string) (salt, digest []byte, valid bool) {
	parts := strings.Split(hash, "$")
	if len(parts) != 3 || parts[0] != "argon2id-v1" {
		return nil, nil, false
	}
	encoding := base64.RawStdEncoding
	salt, saltErr := encoding.DecodeString(parts[1])
	expected, digestErr := encoding.DecodeString(parts[2])
	if saltErr != nil || digestErr != nil || len(salt) != passwordSaltBytes || len(expected) != passwordKeyBytes {
		return nil, nil, false
	}
	return salt, expected, true
}

package nodejoin

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"

	"github.com/google/go-tpm/tpm2"
)

const (
	PXETPMPath      = "/api/v1/node-joins/pxe-tpm"
	MaxPXEBootValue = 1536
	maxTPMEnvelope  = 2*MaxProfileSize + 4096
)

type pxeBootConfig struct {
	Version int    `json:"version"`
	Origin  string `json:"origin"`
	Pin     []byte `json:"pin"`
}

// PXEBootValue is public. It contains only the TLS identity of management.
func PXEBootValue(origin, certificate string) (string, error) {
	pin, err := pairingCertificatePin(origin, certificate)
	if err != nil || len(origin) > 1024 {
		return "", ErrPairing
	}
	data, err := json.Marshal(pxeBootConfig{Version: 1, Origin: origin, Pin: pin[:]})
	if err != nil || base64.RawURLEncoding.EncodedLen(len(data)) > MaxPXEBootValue {
		return "", ErrPairing
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func ValidatePXEBootValue(value string) error {
	_, err := parsePXEBootValue(value)
	return err
}

func parsePXEBootValue(value string) (pxeBootConfig, error) {
	var config pxeBootConfig
	if len(value) == 0 || len(value) > MaxPXEBootValue {
		return config, ErrPairing
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || base64.RawURLEncoding.EncodeToString(data) != value {
		return config, ErrPairing
	}
	decode := json.NewDecoder(bytes.NewReader(data))
	decode.DisallowUnknownFields()
	if decode.Decode(&config) != nil || decode.Decode(new(json.RawMessage)) != io.EOF ||
		config.Version != 1 || len(config.Pin) != sha256.Size || len(config.Origin) > 1024 {
		return config, ErrPairing
	}
	if _, err := httpsOrigin(config.Origin); err != nil {
		return config, ErrPairing
	}
	return config, nil
}

type TPMProfileRequest struct {
	PairingTarget
	EndorsementKey []byte `json:"endorsementKey"`
	ObjectName     []byte `json:"objectName"`
}

type tpmProfileEnvelope struct {
	Credential []byte `json:"credential"`
	Secret     []byte `json:"secret"`
	Profile    []byte `json:"profile"`
}

type TPMProfileRecipient struct {
	Fingerprint string
	key         tpm2.LabeledEncapsulationKey
	name        []byte
}

func (r TPMProfileRequest) Recipient() (TPMProfileRecipient, error) {
	if !PhysicalID(r.SystemUUID) || len(r.Version) == 0 || len(r.Version) > 64 ||
		len(r.EndorsementKey) == 0 || len(r.EndorsementKey) > 512 ||
		len(r.ObjectName) != 2+sha256.Size || binary.BigEndian.Uint16(r.ObjectName) != uint16(tpm2.TPMAlgSHA256) {
		return TPMProfileRecipient{}, ErrPairing
	}
	public, err := x509.ParsePKIXPublicKey(r.EndorsementKey)
	if err != nil {
		return TPMProfileRecipient{}, ErrPairing
	}
	canonical, err := x509.MarshalPKIXPublicKey(public)
	if err != nil || !bytes.Equal(canonical, r.EndorsementKey) {
		return TPMProfileRecipient{}, ErrPairing
	}
	var template tpm2.TPMTPublic
	switch key := public.(type) {
	case *ecdsa.PublicKey:
		if key.Curve != elliptic.P256() {
			return TPMProfileRecipient{}, ErrPairing
		}
		point, err := key.Bytes()
		if err != nil || len(point) != 65 || point[0] != 4 {
			return TPMProfileRecipient{}, ErrPairing
		}
		// Uncompressed P-256 is 0x04 followed by two 32-byte coordinates.
		template = tpm2.ECCEKTemplate
		template.Unique = tpm2.NewTPMUPublicID(tpm2.TPMAlgECC, &tpm2.TPMSECCPoint{
			X: tpm2.TPM2BECCParameter{Buffer: point[1:33:33]},
			Y: tpm2.TPM2BECCParameter{Buffer: point[33:]},
		})
	case *rsa.PublicKey:
		if key.N.BitLen() != 2048 || key.E != 65537 {
			return TPMProfileRecipient{}, ErrPairing
		}
		template = tpm2.RSAEKTemplate
		template.Unique = tpm2.NewTPMUPublicID(tpm2.TPMAlgRSA, &tpm2.TPM2BPublicKeyRSA{Buffer: key.N.Bytes()})
	default:
		return TPMProfileRecipient{}, ErrPairing
	}
	key, err := tpm2.ImportEncapsulationKey(&template)
	if err != nil {
		return TPMProfileRecipient{}, ErrPairing
	}
	digest := sha256.Sum256(canonical)
	return TPMProfileRecipient{Fingerprint: hex.EncodeToString(digest[:]), key: key, name: r.ObjectName}, nil
}

func (r TPMProfileRecipient) Wrap(profile []byte) ([]byte, error) {
	if r.key == nil || len(profile) == 0 || len(profile) > MaxProfileSize {
		return nil, ErrPairing
	}
	key := make([]byte, 32)
	defer clear(key)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	credential, secret, err := tpm2.CreateCredential(rand.Reader, r.key, r.name, key)
	if err != nil {
		return nil, err
	}
	seal, err := tpmProfileCipher(key)
	if err != nil {
		return nil, err
	}
	return json.Marshal(tpmProfileEnvelope{
		Credential: credential, Secret: secret, Profile: seal.Seal(nil, nil, profile, []byte("BBHyper PXE profile v1")),
	})
}

func tpmProfileCipher(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, ErrPairing
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func fetchTPMProfile(ctx context.Context, config pxeBootConfig, request TPMProfileRequest) (tpmProfileEnvelope, error) {
	var envelope tpmProfileEnvelope
	data, err := requestPairing(ctx, request, config.Origin, PXETPMPath, config.Pin, "", maxTPMEnvelope)
	if err != nil || json.Unmarshal(data, &envelope) != nil ||
		len(envelope.Credential) == 0 || len(envelope.Credential) > 1024 || len(envelope.Secret) == 0 || len(envelope.Secret) > 1024 ||
		len(envelope.Profile) == 0 || len(envelope.Profile) > MaxProfileSize+64 {
		return tpmProfileEnvelope{}, ErrPairing
	}
	return envelope, nil
}

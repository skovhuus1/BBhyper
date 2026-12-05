package nodejoin

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/google/go-tpm/tpm2"
	"github.com/google/go-tpm/tpm2/transport"
)

func PXETPMFingerprint(tpm transport.TPM) (string, error) {
	ek, _, public, err := enrollmentEndorsementKey(tpm)
	if err != nil {
		return "", err
	}
	defer tpm2.FlushContext{FlushHandle: ek.ObjectHandle}.Execute(tpm)
	digest := sha256.Sum256(public)
	return hex.EncodeToString(digest[:]), nil
}

// FetchTPMPairedProfile requests the key-bound envelope over pinned HTTPS.
// The temporary TPM objects are flushed whether retrieval succeeds or fails.
func FetchTPMPairedProfile(ctx context.Context, tpm transport.TPM, bootValue string, target PairingTarget) ([]byte, error) {
	if !PhysicalID(target.SystemUUID) || len(target.Version) == 0 || len(target.Version) > 64 {
		return nil, ErrPairing
	}
	config, err := parsePXEBootValue(bootValue)
	if err != nil {
		return nil, err
	}
	ek, subjectTemplate, public, err := enrollmentEndorsementKey(tpm)
	if err != nil {
		return nil, err
	}
	defer tpm2.FlushContext{FlushHandle: ek.ObjectHandle}.Execute(tpm)
	create := tpm2.CreatePrimary{PrimaryHandle: tpm2.TPMRHOwner, InPublic: tpm2.New2B(subjectTemplate)}
	subject, err := create.Execute(tpm)
	if err != nil {
		return nil, fmt.Errorf("create temporary TPM registration object: %w", err)
	}
	defer tpm2.FlushContext{FlushHandle: subject.ObjectHandle}.Execute(tpm)
	envelope, err := fetchTPMProfile(ctx, config, TPMProfileRequest{
		PairingTarget: target, EndorsementKey: public, ObjectName: subject.Name.Buffer,
	})
	if err != nil {
		return nil, err
	}
	activate := tpm2.ActivateCredential{
		ActivateHandle: tpm2.NamedHandle{Handle: subject.ObjectHandle, Name: subject.Name},
		KeyHandle: tpm2.AuthHandle{
			Handle: ek.ObjectHandle, Name: ek.Name, Auth: tpm2.Policy(tpm2.TPMAlgSHA256, 16, endorsementPolicy),
		},
		CredentialBlob: tpm2.TPM2BIDObject{Buffer: envelope.Credential},
		Secret:         tpm2.TPM2BEncryptedSecret{Buffer: envelope.Secret},
	}
	credential, err := activate.Execute(tpm)
	if err != nil {
		return nil, fmt.Errorf("activate the TPM registration credential: %w", err)
	}
	defer clear(credential.CertInfo.Buffer)
	cipher, err := tpmProfileCipher(credential.CertInfo.Buffer)
	if err != nil {
		return nil, err
	}
	data, err := cipher.Open(nil, nil, envelope.Profile, []byte("BBHyper PXE profile v1"))
	if err != nil || len(data) > MaxProfileSize || !validPairedProfile(data, config.Origin, target) {
		clear(data)
		return nil, ErrPairing
	}
	return data, nil
}

func endorsementPolicy(tpm transport.TPM, handle tpm2.TPMISHPolicy, nonce tpm2.TPM2BNonce) error {
	command := tpm2.PolicySecret{AuthHandle: tpm2.TPMRHEndorsement, PolicySession: handle, NonceTPM: nonce}
	_, err := command.Execute(tpm)
	return err
}

func enrollmentEndorsementKey(tpm transport.TPM) (*tpm2.CreatePrimaryResponse, tpm2.TPMTPublic, []byte, error) {
	var resultErr error
	for _, pair := range [][2]tpm2.TPMTPublic{
		{tpm2.ECCEKTemplate, tpm2.ECCSRKTemplate}, {tpm2.RSAEKTemplate, tpm2.RSASRKTemplate},
	} {
		create := tpm2.CreatePrimary{PrimaryHandle: tpm2.TPMRHEndorsement, InPublic: tpm2.New2B(pair[0])}
		response, err := create.Execute(tpm)
		if err != nil {
			resultErr = errors.Join(resultErr, err)
			continue
		}
		public, err := endorsementSPKI(response)
		if err != nil {
			_, _ = (tpm2.FlushContext{FlushHandle: response.ObjectHandle}).Execute(tpm)
			return nil, tpm2.TPMTPublic{}, nil, err
		}
		return response, pair[1], public, nil
	}
	return nil, tpm2.TPMTPublic{}, nil, fmt.Errorf("read a standard TPM 2.0 endorsement key: %w", resultErr)
}

func endorsementSPKI(response *tpm2.CreatePrimaryResponse) ([]byte, error) {
	publicArea, err := response.OutPublic.Contents()
	if err != nil {
		return nil, err
	}
	key, err := tpm2.Pub(*publicArea)
	if err != nil {
		return nil, err
	}
	return x509.MarshalPKIXPublicKey(key)
}

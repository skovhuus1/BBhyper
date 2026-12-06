package compute

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
)

// LiveMigrationDiskFinalization is signed by the receiving invocation after
// it has finished receiving RAM, stopped NBD, and flushed the reserved disk.
type LiveMigrationDiskFinalization struct {
	Destination LiveMigrationVMRequest `json:"destination"`
	Binding     string                 `json:"binding"`
	Signature   []byte                 `json:"signature"`
}

func (proof LiveMigrationDiskFinalization) digest() [sha256.Size]byte {
	proof.Signature = nil
	body, _ := json.Marshal(proof)
	return sha256.Sum256(append([]byte("BBHyper finalized migration disk v1\n"), body...))
}

func (proof LiveMigrationDiskFinalization) ValidFor(plan LiveMigrationPeerPlan) bool {
	if !plan.ValidDiskTransport() || proof.Binding != plan.Binding() || len(proof.Signature) == 0 || len(proof.Signature) > 80 {
		return false
	}
	destination, certificate := plan.Stream.Peer, plan.Stream.PeerCertificate
	if plan.Stream.Receiving {
		destination, certificate = plan.Stream.Local, plan.Stream.TLS.Certificate
	}
	if proof.Destination != destination {
		return false
	}
	request := LiveMigrationTLSRequest{VM: destination, Receiving: true}
	leaf, err := request.verifyCertificate(LiveMigrationTLSCertificate{Authority: plan.Stream.TLS.Authority, Certificate: certificate})
	if err != nil {
		return false
	}
	key, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	digest := proof.digest()
	return ok && ecdsa.VerifyASN1(key, digest[:], proof.Signature)
}

func (identity *LiveMigrationTLSIdentity) signDiskFinalization(proof LiveMigrationDiskFinalization) (LiveMigrationDiskFinalization, error) {
	if !identity.request.Receiving || identity.request.VM != proof.Destination || !proof.Destination.usesReservedDisk() {
		return LiveMigrationDiskFinalization{}, ErrLiveMigrationTLSIdentity
	}
	digest := proof.digest()
	signature, err := ecdsa.SignASN1(rand.Reader, identity.key, digest[:])
	if err != nil {
		return LiveMigrationDiskFinalization{}, err
	}
	proof.Signature = signature
	return proof, nil
}

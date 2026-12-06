package compute

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"slices"
	"time"
)

const (
	liveMigrationCredentialLimit = 4096
	liveMigrationTLSLifetime     = 2 * time.Hour
	liveMigrationTLSClockSkew    = 5 * time.Minute
)

var ErrLiveMigrationTLSIdentity = errors.New("invalid live migration TLS identity")

// LiveMigrationTLSRequest carries just the public CSR for the host's exact VM
// invocation. The private key is generated and retained by that host.
type LiveMigrationTLSRequest struct {
	VM        LiveMigrationVMRequest `json:"vm"`
	Receiving bool                   `json:"receiving"`
	CSR       []byte                 `json:"csr"`
}

type LiveMigrationTLSCertificate struct {
	Authority   []byte `json:"authority"`
	Certificate []byte `json:"certificate"`
}

// LiveMigrationStream identifies both invocations and the certificates for a
// connection that the host transport has already opened.
type LiveMigrationStream struct {
	Local           LiveMigrationVMRequest      `json:"local"`
	Peer            LiveMigrationVMRequest      `json:"peer"`
	Receiving       bool                        `json:"receiving"`
	TLS             LiveMigrationTLSCertificate `json:"tls"`
	PeerCertificate []byte                      `json:"peerCertificate"`
}

func (s LiveMigrationStream) Valid() bool {
	return s.Local.Valid() && s.Peer.Valid() && s.Local.Handoff == s.Peer.Handoff &&
		s.Local.DefinitionRevision == s.Peer.DefinitionRevision && validMigrationDER(s.TLS.Authority) &&
		validMigrationDER(s.TLS.Certificate) && validMigrationDER(s.PeerCertificate)
}

func validMigrationDER(der []byte) bool {
	return len(der) > 0 && len(der) <= liveMigrationCredentialLimit
}

type LiveMigrationTLSIdentity struct {
	request LiveMigrationTLSRequest
	key     *ecdsa.PrivateKey
}

func (r LiveMigrationTLSRequest) subject() pkix.Name {
	role := "source-"
	if r.Receiving {
		role = "target-"
	}
	encoded, _ := json.Marshal(r.VM)
	digest := sha256.Sum256(encoded)
	return pkix.Name{CommonName: role + r.VM.Invocation + ".migration.bbhyper",
		SerialNumber: hex.EncodeToString(digest[:])}
}

func migrationTLSAuthorityName(vm LiveMigrationVMRequest) string {
	return vm.Handoff.ID + ".migration.bbhyper"
}

func (r LiveMigrationTLSRequest) DNSName() string { return r.subject().CommonName }

func (r LiveMigrationTLSRequest) usage() x509.ExtKeyUsage {
	if r.Receiving {
		return x509.ExtKeyUsageServerAuth
	}
	return x509.ExtKeyUsageClientAuth
}

func (r LiveMigrationTLSRequest) ValidFor(vm LiveMigrationVMRequest, receiving bool) bool {
	_, err := r.publicKey()
	return r.VM == vm && r.Receiving == receiving && err == nil
}

func (r LiveMigrationTLSRequest) publicKey() (*ecdsa.PublicKey, error) {
	if !r.VM.Valid() || (!r.Receiving && r.VM.usesReservedDisk()) || len(r.CSR) == 0 || len(r.CSR) > liveMigrationCredentialLimit {
		return nil, ErrLiveMigrationTLSIdentity
	}
	csr, err := x509.ParseCertificateRequest(r.CSR)
	if err != nil {
		return nil, ErrLiveMigrationTLSIdentity
	}
	subject := r.subject()
	key, ok := csr.PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() || csr.CheckSignature() != nil ||
		csr.Subject.CommonName != subject.CommonName || csr.Subject.SerialNumber != subject.SerialNumber ||
		!slices.Equal(csr.DNSNames, []string{subject.CommonName}) ||
		len(csr.EmailAddresses)+len(csr.IPAddresses)+len(csr.URIs) != 0 {
		return nil, ErrLiveMigrationTLSIdentity
	}
	return key, nil
}

func NewLiveMigrationTLSIdentity(vm LiveMigrationVMRequest, receiving bool) (*LiveMigrationTLSIdentity, error) {
	if !vm.Valid() || (!receiving && vm.usesReservedDisk()) {
		return nil, ErrLiveMigrationTLSIdentity
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	request := LiveMigrationTLSRequest{VM: vm, Receiving: receiving}
	subject := request.subject()
	request.CSR, err = x509.CreateCertificateRequest(rand.Reader,
		&x509.CertificateRequest{Subject: subject, DNSNames: []string{subject.CommonName}}, key)
	if err != nil {
		return nil, err
	}
	return &LiveMigrationTLSIdentity{request: request, key: key}, nil
}

func (identity *LiveMigrationTLSIdentity) Request() LiveMigrationTLSRequest {
	request := identity.request
	request.CSR = slices.Clone(request.CSR)
	return request
}

// SignLiveMigrationTLS creates a one-job CA, issuing only the matching source
// and destination credentials. No private key leaves the signing function or
// the host that generated it.
func SignLiveMigrationTLS(source, target LiveMigrationTLSRequest) (LiveMigrationTLSCertificate, LiveMigrationTLSCertificate, error) {
	empty := LiveMigrationTLSCertificate{}
	if source.Receiving || !target.Receiving || source.VM.Handoff != target.VM.Handoff ||
		source.VM.DefinitionRevision != target.VM.DefinitionRevision {
		return empty, empty, ErrLiveMigrationTLSIdentity
	}
	sourceKey, err := source.publicKey()
	if err != nil {
		return empty, empty, err
	}
	targetKey, err := target.publicKey()
	if err != nil || sourceKey.Equal(targetKey) {
		return empty, empty, ErrLiveMigrationTLSIdentity
	}
	authorityKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return empty, empty, err
	}
	now := time.Now().UTC()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: migrationTLSAuthorityName(source.VM)},
		NotBefore: now.Add(-liveMigrationTLSClockSkew), NotAfter: now.Add(liveMigrationTLSLifetime),
		KeyUsage: x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true}
	root, err := x509.CreateCertificate(rand.Reader, ca, ca, authorityKey.Public(), authorityKey)
	if err != nil {
		return empty, empty, err
	}
	issue := func(request LiveMigrationTLSRequest, key *ecdsa.PublicKey, serial int64) (LiveMigrationTLSCertificate, error) {
		subject := request.subject()
		leaf := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: subject, DNSNames: []string{subject.CommonName},
			NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature,
			ExtKeyUsage: []x509.ExtKeyUsage{request.usage()}, BasicConstraintsValid: true}
		cert, err := x509.CreateCertificate(rand.Reader, leaf, ca, key, authorityKey)
		return LiveMigrationTLSCertificate{Authority: slices.Clone(root), Certificate: cert}, err
	}
	first, err := issue(source, sourceKey, 2)
	if err != nil {
		return empty, empty, err
	}
	second, err := issue(target, targetKey, 3)
	if err != nil {
		return empty, empty, err
	}
	return first, second, nil
}

func (r LiveMigrationTLSRequest) verifyCertificate(signed LiveMigrationTLSCertificate) (*x509.Certificate, error) {
	if !validMigrationDER(signed.Authority) || !validMigrationDER(signed.Certificate) {
		return nil, ErrLiveMigrationTLSIdentity
	}
	ca, err := x509.ParseCertificate(signed.Authority)
	if err != nil || !ca.IsCA || !ca.MaxPathLenZero || ca.Subject.CommonName != migrationTLSAuthorityName(r.VM) ||
		ca.CheckSignatureFrom(ca) != nil || ca.NotAfter.Sub(ca.NotBefore) > liveMigrationTLSLifetime+liveMigrationTLSClockSkew {
		return nil, ErrLiveMigrationTLSIdentity
	}
	cert, err := x509.ParseCertificate(signed.Certificate)
	subject := r.subject()
	if err != nil || cert.IsCA || cert.Subject.CommonName != subject.CommonName || cert.Subject.SerialNumber != subject.SerialNumber ||
		!slices.Equal(cert.DNSNames, []string{subject.CommonName}) || len(cert.IPAddresses)+len(cert.EmailAddresses)+len(cert.URIs) != 0 ||
		cert.KeyUsage != x509.KeyUsageDigitalSignature || !slices.Equal(cert.ExtKeyUsage, []x509.ExtKeyUsage{r.usage()}) ||
		cert.NotAfter.After(ca.NotAfter) || cert.NotBefore.Before(ca.NotBefore) {
		return nil, ErrLiveMigrationTLSIdentity
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, DNSName: subject.CommonName, KeyUsages: []x509.ExtKeyUsage{r.usage()}}); err != nil {
		return nil, ErrLiveMigrationTLSIdentity
	}
	return cert, nil
}

// writeCredentials populates a new private directory reserved by the caller.
// QEMU reads these files before the agent discards the directory.
func (identity *LiveMigrationTLSIdentity) writeCredentials(directory *os.Root, signed LiveMigrationTLSCertificate) error {
	r := identity.request
	cert, err := r.verifyCertificate(signed)
	if err != nil || !identity.key.PublicKey.Equal(cert.PublicKey) {
		return ErrLiveMigrationTLSIdentity
	}
	private, err := x509.MarshalPKCS8PrivateKey(identity.key)
	if err != nil {
		return err
	}
	defer clear(private)
	role := "client"
	if r.Receiving {
		role = "server"
	}
	for _, entry := range []struct {
		name, kind string
		data       []byte
	}{
		{"ca-cert.pem", "CERTIFICATE", signed.Authority},
		{role + "-cert.pem", "CERTIFICATE", signed.Certificate},
		{role + "-key.pem", "PRIVATE KEY", private},
	} {
		file, err := directory.OpenFile(entry.name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		writeErr := pem.Encode(file, &pem.Block{Type: entry.kind, Bytes: entry.data})
		if err := errors.Join(writeErr, file.Close()); err != nil {
			return err
		}
	}
	return nil
}

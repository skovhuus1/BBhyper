package nodejoin

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const (
	ListenerDirName = "managed"
	bindingName     = "binding.json"
)

type listenerBinding struct {
	LaunchID   string
	Origin     string
	Address    string
	Controller string
}

type Listener struct {
	Bind        string
	Token       string
	Authority   []byte
	Certificate tls.Certificate
}

func ReadListener(dir string) (Listener, error) {
	record, err := os.ReadFile(filepath.Join(dir, bindingName))
	if err != nil {
		return Listener{}, err
	}
	var binding listenerBinding
	if err := json.Unmarshal(record, &binding); err != nil || !PhysicalID(binding.LaunchID) {
		return Listener{}, ErrIdentity
	}
	if _, ok := Address(binding.Address); !ok {
		return Listener{}, ErrIdentity
	}
	authority, err := os.ReadFile(filepath.Join(dir, "controller.crt"))
	if err != nil {
		return Listener{}, err
	}
	controller, err := Leaf(string(authority), x509.ExtKeyUsageClientAuth, "")
	if err != nil || certificateDigest(controller) != binding.Controller {
		return Listener{}, ErrIdentity
	}
	token, err := os.ReadFile(filepath.Join(dir, "token"))
	if err != nil {
		return Listener{}, err
	}
	defer clear(token)
	if _, ok := SecretDigest(string(token)); !ok {
		return Listener{}, ErrIdentity
	}
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"))
	if err != nil || cert.Leaf == nil || cert.Leaf.VerifyHostname(binding.Address) != nil {
		return Listener{}, ErrIdentity
	}
	return Listener{Bind: net.JoinHostPort(binding.Address, Port), Token: string(token), Authority: authority, Certificate: cert}, nil
}

func certificateDigest(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

// PrepareListener binds a single node-side identity to the approved controller
// and address. The same profile reuses the saved key and agent token.
func PrepareListener(parent string, p Profile) (Listener, error) {
	controller, err := Leaf(p.ControllerCert, x509.ExtKeyUsageClientAuth, "")
	if err != nil {
		return Listener{}, err
	}
	dir := filepath.Join(parent, ListenerDirName)
	binding := listenerBinding{LaunchID: p.LaunchID, Origin: p.Origin, Address: p.NodeAddress, Controller: certificateDigest(controller)}
	record, err := os.ReadFile(filepath.Join(dir, bindingName))
	if err == nil {
		var saved listenerBinding
		if json.Unmarshal(record, &saved) != nil || saved != binding {
			return Listener{}, ErrIdentity
		}
		return ReadListener(dir)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return Listener{}, err
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		return Listener{}, ErrIdentity
	}
	if time.Now().After(p.ExpiresAt) {
		return Listener{}, ErrProfile
	}
	stage, err := os.MkdirTemp(parent, ".managed-")
	if err != nil {
		return Listener{}, err
	}
	defer os.RemoveAll(stage)
	encoded, err := json.Marshal(binding)
	if err != nil {
		return Listener{}, err
	}
	secret, err := RandomSecret()
	if err != nil {
		return Listener{}, err
	}
	cert, key, err := serverKey(p.NodeAddress)
	if err != nil {
		return Listener{}, err
	}
	defer clear(key)
	for filename, data := range map[string][]byte{
		bindingName: encoded, "token": []byte(secret), "controller.crt": []byte(p.ControllerCert), "tls.crt": cert, "tls.key": key,
	} {
		if err := writeNewFile(filepath.Join(stage, filename), data); err != nil {
			return Listener{}, err
		}
	}
	if err := syncDirectory(stage); err != nil {
		return Listener{}, err
	}
	if err := os.Rename(stage, dir); err != nil {
		return Listener{}, err
	}
	if err := syncDirectory(parent); err != nil {
		return Listener{}, err
	}
	return ReadListener(dir)
}

func writeNewFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	return errors.Join(writeErr, f.Sync(), f.Close())
}

func syncDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func serverKey(address string) ([]byte, []byte, error) {
	ip, valid := Address(address)
	if !valid {
		return nil, nil, ErrProfile
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	defer clear(private)
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, err
	}
	serial.Add(serial, big.NewInt(1))
	now := time.Now()
	leaf := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "BBHyper managed host"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(2, 0, 0), IPAddresses: []net.IP{net.IP(ip.AsSlice())},
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	raw, err := x509.CreateCertificate(rand.Reader, leaf, leaf, public, private)
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return nil, nil, err
	}
	defer clear(der)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

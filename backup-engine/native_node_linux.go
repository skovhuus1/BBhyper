package backup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/coreos/go-systemd/v22/daemon"
	"golang.org/x/sys/unix"
)

const (
	nativeBackupConfig = "configuration.json"
	nativeBackupCert   = "/var/lib/bbhyper/credentials/backup-node/tls.crt"
	nativeBackupKey    = "/var/lib/bbhyper/credentials/backup-node/tls.key"
)

type nativeBackupExportConfig struct {
	NativeBackupExport
	TokenHash [32]byte `json:"tokenHash"`
}

type nativeBackupConfiguration struct {
	Enabled bool                       `json:"enabled"`
	Exports []nativeBackupExportConfig `json:"exports"`
}

func (config nativeBackupConfiguration) export(id string) int {
	for index, export := range config.Exports {
		if export.ID == id {
			return index
		}
	}
	return -1
}

func readNativeBackupConfiguration(root *os.Root) (nativeBackupConfiguration, error) {
	raw, err := readMetadata(root, nativeBackupConfig, 128<<10)
	if errors.Is(err, os.ErrNotExist) {
		return nativeBackupConfiguration{}, nil
	}
	var config nativeBackupConfiguration
	if err != nil {
		return config, err
	}
	if json.Unmarshal(raw, &config) != nil || len(config.Exports) > nativeBackupExports {
		return nativeBackupConfiguration{}, ErrNativeBackupNode
	}
	seen := make(map[string]bool, len(config.Exports))
	for _, entry := range config.Exports {
		request := NativeBackupNodeCommand{Action: "create-export", ID: entry.ID, Name: entry.Name, LimitBytes: entry.LimitBytes}
		if !request.Valid() || seen[entry.ID] || entry.TokenHash == ([32]byte{}) {
			return nativeBackupConfiguration{}, ErrNativeBackupNode
		}
		seen[entry.ID] = true
	}
	return config, nil
}

func writeNativeBackupConfiguration(directory *Repository, config nativeBackupConfiguration) error {
	raw, err := json.Marshal(config)
	if err != nil {
		return err
	}
	return replacePrivateBackupMetadata(directory, nativeBackupConfig, raw)
}

func replacePrivateBackupMetadata(directory *Repository, name string, raw []byte) error {
	stage := ".bbhyper-config-" + rand.Text()
	defer directory.root.Remove(stage)
	if err := writeMetadata(directory.root, stage, raw); err != nil {
		return err
	}
	if err := directory.root.Rename(stage, name); err != nil {
		return err
	}
	return directory.dir.Sync()
}

func configureNativeBackupNode(path string, command NativeBackupNodeCommand) (NativeBackupNodeState, error) {
	if !command.Valid() {
		return NativeBackupNodeState{}, ErrNativeBackupNode
	}
	directory, err := openDirectory(path)
	if err != nil {
		return NativeBackupNodeState{}, err
	}
	defer directory.Close()
	if command.Action != "status" {
		if err := tryBackupLock(directory.dir, unix.LOCK_EX); err != nil {
			return NativeBackupNodeState{}, err
		}
	}
	config, err := readNativeBackupConfiguration(directory.root)
	if err != nil {
		return NativeBackupNodeState{}, err
	}
	token, changed, err := mutateNativeBackupNode(directory, &config, command)
	if err != nil {
		return NativeBackupNodeState{}, err
	}
	if changed {
		if err := writeNativeBackupConfiguration(directory, config); err != nil {
			return NativeBackupNodeState{}, err
		}
	}
	result := NativeBackupNodeState{Enabled: config.Enabled, Exports: make([]NativeBackupExport, 0, len(config.Exports)), Token: token}
	for _, export := range config.Exports {
		result.Exports = append(result.Exports, export.NativeBackupExport)
	}
	if token != "" {
		result.TokenExportID = command.ID
	}
	return result, nil
}

func mutateNativeBackupNode(directory *Repository, config *nativeBackupConfiguration, command NativeBackupNodeCommand) (token string, changed bool, err error) {
	index := config.export(command.ID)
	switch command.Action {
	case "status":
		return "", false, nil
	case "enable", "disable":
		enabled := command.Action == "enable"
		changed = config.Enabled != enabled
		config.Enabled = enabled
		return "", changed, nil
	case "create-export":
		if index >= 0 {
			saved := config.Exports[index]
			if saved.Name != command.Name || saved.LimitBytes != command.LimitBytes {
				return "", false, ErrNativeBackupNode
			}
			return "", false, nil
		}
		if len(config.Exports) >= nativeBackupExports {
			return "", false, ErrNativeBackupNode
		}
		if err := directory.root.Mkdir(command.ID, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", false, err
		}
		export, err := openNativeBackupExport(directory.root, command.ID)
		if err != nil {
			return "", false, err
		}
		export.Close()
		if err := directory.dir.Sync(); err != nil {
			return "", false, err
		}
		config.Exports = append(config.Exports, nativeBackupExportConfig{NativeBackupExport: NativeBackupExport{
			ID: command.ID, Name: command.Name, Enabled: true, LimitBytes: command.LimitBytes,
		}})
		index = len(config.Exports) - 1
	case "enable-export", "disable-export":
		if index < 0 {
			return "", false, ErrNativeBackupNode
		}
		enabled := command.Action == "enable-export"
		changed = config.Exports[index].Enabled != enabled
		config.Exports[index].Enabled = enabled
		return "", changed, nil
	case "rotate-token":
		if index < 0 {
			return "", false, ErrNativeBackupNode
		}
	}
	var secret [32]byte
	rand.Read(secret[:])
	token = base64.RawURLEncoding.EncodeToString(secret[:])
	config.Exports[index].TokenHash = sha256.Sum256([]byte(token))
	return token, true, nil
}

func openNativeBackupExport(root *os.Root, id string) (*Repository, error) {
	entry, err := root.Lstat(id)
	if err != nil || !entry.IsDir() {
		return nil, ErrNativeBackupNode
	}
	sub, err := root.OpenRoot(id)
	if err != nil {
		return nil, err
	}
	directory, err := privateDirectory(sub)
	if err != nil {
		sub.Close()
		return nil, err
	}
	info, err := directory.Stat()
	if err != nil || !os.SameFile(entry, info) {
		directory.Close()
		sub.Close()
		return nil, ErrNativeBackupNode
	}
	return &Repository{root: sub, dir: directory}, nil
}

func nativeBackupAddress(certificate string) (string, string, error) {
	raw, err := os.ReadFile(certificate)
	if err != nil {
		return "", "", err
	}
	block, _ := pem.Decode(raw)
	if len(raw) > 64<<10 || block == nil || block.Type != "CERTIFICATE" {
		return "", "", ErrNativeBackupNode
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || len(cert.IPAddresses) != 1 {
		return "", "", ErrNativeBackupNode
	}
	address, ok := netip.AddrFromSlice(cert.IPAddresses[0])
	if !ok || !address.IsGlobalUnicast() {
		return "", "", ErrNativeBackupNode
	}
	return net.JoinHostPort(address.Unmap().String(), NativeBackupPort), strings.TrimSpace(string(raw)), nil
}

func ConfigureNativeBackupNode(command NativeBackupNodeCommand) (NativeBackupNodeState, error) {
	var address, certificate string
	if command.Action == "enable" {
		var err error
		address, certificate, err = nativeBackupAddress(nativeBackupCert)
		if err != nil {
			return NativeBackupNodeState{}, err
		}
	}
	state, err := configureNativeBackupNode(NativeBackupStateDir, command)
	if err != nil {
		return state, err
	}
	if address == "" {
		address, certificate, _ = nativeBackupAddress(nativeBackupCert)
	}
	if address != "" {
		state.Origin, state.CertificateAuthority = "https://"+address, certificate
	}
	return state, nil
}

func RunNativeBackupNode(ctx context.Context) error {
	directory, err := openDirectory(NativeBackupStateDir)
	if err != nil {
		return err
	}
	defer directory.Close()
	config, err := readNativeBackupConfiguration(directory.root)
	if err != nil || !config.Enabled {
		return err
	}
	address, _, err := nativeBackupAddress(nativeBackupCert)
	if err != nil {
		return err
	}
	certificate, err := tls.LoadX509KeyPair(nativeBackupCert, nativeBackupKey)
	if err != nil {
		return err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer listener.Close()
	server := &http.Server{
		Addr: address, Handler: nativeBackupReceiver{directory: directory},
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{certificate}},
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 45 * time.Second,
		MaxHeaderBytes: 16 << 10,
	}
	if _, err := daemon.SdNotify(false, daemon.SdNotifyReady); err != nil {
		return err
	}
	result := make(chan error, 1)
	go func() { result <- server.ServeTLS(listener, "", "") }()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			return server.Close()
		}
		return nil
	}
}

func CheckNativeBackupNode() error {
	state, err := configureNativeBackupNode(NativeBackupStateDir, NativeBackupNodeCommand{Action: "status"})
	if err == nil && !state.Enabled {
		return ErrNativeBackupNode
	}
	return err
}

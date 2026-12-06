//go:build linux

package compute

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	liveMigrationFD        = "bbhyper-migration"
	liveMigrationTLSPrefix = "bbhyper-migration-tls-"
)

var errMigrationMonitorState = errors.New("QEMU is not in the expected live migration state")

type liveMigrationEndpoint struct {
	incoming        bool
	operationID     string
	credentials     string
	destinationName string
}

// startLiveMigration hands a connected host socket to the QEMU process that
// owns this monitor. The caller provisions the exact invocation's certificates.
func (monitor *qmp) startLiveMigration(stream *os.File, endpoint liveMigrationEndpoint) error {
	if stream == nil || !ValidID(endpoint.operationID) || !filepath.IsAbs(endpoint.credentials) ||
		(endpoint.incoming && endpoint.destinationName != "") || (!endpoint.incoming && endpoint.destinationName == "") {
		return errors.New("invalid live migration endpoint")
	}
	if err := requireConnectedMigrationSocket(stream); err != nil {
		return err
	}
	replace, err := monitor.prepareMigrationStream(endpoint.incoming)
	if err != nil {
		return err
	}
	if replace {
		if err := clearQEMULiveMigrationTLS(monitor); err != nil {
			return err
		}
	}

	capabilities := []map[string]any{
		{"capability": "late-block-activate", "state": true},
		{"capability": "postcopy-ram", "state": false},
		{"capability": "pause-before-switchover", "state": !endpoint.incoming},
	}
	if err := monitor.callWith("migrate-set-capabilities", map[string]any{"capabilities": capabilities}, nil); err != nil {
		return err
	}
	role, command := "client", "migrate"
	if endpoint.incoming {
		role, command = "server", "migrate-incoming"
	}
	tlsID := liveMigrationTLSPrefix + endpoint.operationID
	if err := monitor.addMigrationTLS(tlsID, endpoint.credentials, role); err != nil {
		return err
	}
	parameters := map[string]string{"tls-creds": tlsID}
	if !endpoint.incoming {
		parameters["tls-hostname"] = endpoint.destinationName
	}
	if err := monitor.callWith("migrate-set-parameters", parameters, nil); err != nil {
		_ = monitor.callWith("object-del", map[string]string{"id": tlsID}, nil)
		return err
	}
	if err := monitor.callWithFile("getfd", map[string]string{"fdname": liveMigrationFD}, stream, nil); err != nil {
		_ = monitor.callWith("closefd", map[string]string{"fdname": liveMigrationFD}, nil)
		_ = monitor.callWith("migrate-set-parameters", map[string]string{"tls-creds": ""}, nil)
		_ = monitor.callWith("object-del", map[string]string{"id": tlsID}, nil)
		return err
	}
	// If the reply is lost, the caller must reconcile query-migrate before
	// closing the endpoint or attempting a different operation.
	return monitor.callWith(command, map[string]string{"uri": "fd:" + liveMigrationFD}, nil)
}

func (monitor *qmp) addMigrationTLS(id, directory, role string) error {
	// BBHyper validates its own per-invocation chain and key before installing
	// them. Some QEMU versions also require key encipherment in their local
	// sanity check, which is not a usage for these ECDSA signing keys.
	return monitor.callWith("object-add", map[string]any{
		"qom-type": "tls-creds-x509", "id": id, "dir": directory, "endpoint": role,
		"verify-peer": true, "sanity-check": false,
	}, nil)
}

func (monitor *qmp) prepareMigrationStream(receiving bool) (bool, error) {
	var machine Status
	var migration struct {
		Status string `json:"status"`
	}
	if err := monitor.call("query-status", &machine); err != nil {
		return false, err
	}
	if (receiving && (machine.Running || machine.State != "inmigrate")) ||
		(!receiving && (!machine.Running || machine.State != "running")) {
		return false, errMigrationMonitorState
	}
	if err := monitor.call("query-migrate", &migration); err != nil {
		return false, err
	}
	switch migration.Status {
	case "", "none":
		return false, nil
	case "failed", "cancelled":
		return true, nil
	default:
		return false, errMigrationMonitorState
	}
}

// clearQEMULiveMigrationTLS is used only after QEMU confirms a terminal outcome.
// A different monitor caller's TLS configuration must never be replaced.
func clearQEMULiveMigrationTLS(monitor *qmp) error {
	tlsID, err := qemuMigrationTLSIdentity(monitor)
	if err != nil {
		return err
	}
	operation, ours := strings.CutPrefix(tlsID, liveMigrationTLSPrefix)
	if !ours || !ValidID(operation) {
		return errMigrationMonitorState
	}
	if err := monitor.callWith("migrate-set-parameters", map[string]string{"tls-creds": "", "tls-hostname": ""}, nil); err != nil {
		return err
	}
	return monitor.callWith("object-del", map[string]string{"id": tlsID}, nil)
}

func qemuMigrationTLSIdentity(monitor *qmp) (string, error) {
	var parameters struct {
		Credentials string `json:"tls-creds"`
	}
	err := monitor.call("query-migrate-parameters", &parameters)
	return parameters.Credentials, err
}

func requireConnectedMigrationSocket(stream *os.File) error {
	var port int
	defer runtime.KeepAlive(stream)
	descriptor := int(stream.Fd())
	kind, err := unix.GetsockoptInt(descriptor, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || kind != unix.SOCK_STREAM {
		return errors.New("live migration requires a connected TCP stream")
	}
	peer, err := unix.Getpeername(descriptor)
	if err != nil {
		return fmt.Errorf("live migration TCP connection: %w", err)
	}
	switch address := peer.(type) {
	case *unix.SockaddrInet4:
		port = address.Port
	case *unix.SockaddrInet6:
		port = address.Port
	}
	if port == 0 {
		return errors.New("live migration requires a connected TCP peer")
	}
	return nil
}

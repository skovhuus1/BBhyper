//go:build linux

package compute

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/cluster-engine"
)

// StartLiveMigrationStream hands the connected TCP stream to the reserved
// QEMU process. The caller retains ownership of its copy of the descriptor.
func StartLiveMigrationStream(ctx context.Context, input LiveMigrationStream, stream *os.File) error {
	if !input.Valid() {
		return cluster.ErrOwnershipConflict
	}
	if input.Local.usesReservedDisk() || input.Peer.usesReservedDisk() {
		return cluster.ErrLiveMigrationNotReady
	}
	return withAuthorizedLiveMigrationTLSEndpoint(ctx, input.Local, input.Receiving, func(socket, unit string, sourcePID int32) error {
		if !input.Receiving {
			if err := checkNoLiveMigrationSourceMirror(DefinitionsDir, input.Local.Handoff.ID); err != nil {
				return err
			}
		}
		return startLiveMigrationStream(ctx, input, stream, liveMigrationRuntimeDirectory, liveMigrationKeyDirectory, socket, unit, sourcePID)
	})
}

// withCertifiedMigrationMonitor runs under the definition lock held by the
// authorized endpoint. The certificate pair and monitor must match that boot.
func withCertifiedMigrationMonitor(ctx context.Context, input LiveMigrationStream, socket, unitName string, sourcePID int32,
	action func(context.Context, *qmp, *unix.Ucred, *LiveMigrationTLSIdentity, LiveMigrationTLSRequest) error,
) error {
	unit, err := readLiveMigrationUnit(ctx, unitName)
	if err != nil {
		return err
	}
	if unit.state != "active" || unit.invocation != input.Local.Invocation || unit.pid <= 1 ||
		!validLiveMigrationUnitGroup(unit.group, unitName) {
		return cluster.ErrOwnershipConflict
	}
	if err := checkLiveMigrationDirectory(liveMigrationKeyDirectory, 0700); err != nil {
		return err
	}
	remote := LiveMigrationTLSRequest{VM: input.Peer, Receiving: !input.Receiving}
	if _, err := remote.verifyCertificate(LiveMigrationTLSCertificate{Authority: input.TLS.Authority, Certificate: input.PeerCertificate}); err != nil {
		return err
	}
	probe, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return withMonitor(probe, socket, func(monitor *qmp) error {
		peer, err := liveMigrationMonitorPeer(monitor, unit.group)
		if err != nil {
			return err
		}
		if !input.Receiving && sourcePID != peer.Pid {
			return cluster.ErrOwnershipConflict
		}
		identity, err := loadLiveMigrationTLSIdentity(liveMigrationKeyDirectory, input.Local, input.Receiving, peer.Pid)
		if err != nil {
			return err
		}
		signed, err := identity.request.verifyCertificate(input.TLS)
		if err != nil || !identity.key.PublicKey.Equal(signed.PublicKey) {
			return ErrLiveMigrationTLSIdentity
		}
		return action(probe, monitor, peer, identity, remote)
	})
}

func startLiveMigrationStream(ctx context.Context, input LiveMigrationStream, stream *os.File,
	runtime, keys, socket, unitName string, sourcePID int32,
) error {
	if !input.Valid() || stream == nil {
		return cluster.ErrOwnershipConflict
	}
	if err := requireConnectedMigrationSocket(stream); err != nil {
		return err
	}
	if err := checkLiveMigrationDirectory(runtime, 0711); err != nil {
		return err
	}
	if err := checkLiveMigrationDirectory(keys, 0700); err != nil {
		return err
	}
	remote := LiveMigrationTLSRequest{VM: input.Peer, Receiving: !input.Receiving}
	if _, err := remote.verifyCertificate(LiveMigrationTLSCertificate{Authority: input.TLS.Authority, Certificate: input.PeerCertificate}); err != nil {
		return err
	}
	unit, err := readLiveMigrationUnit(ctx, unitName)
	if err != nil {
		return err
	}
	if unit.state != "active" || unit.invocation != input.Local.Invocation || unit.pid <= 1 || !validLiveMigrationUnitGroup(unit.group, unitName) {
		return cluster.ErrOwnershipConflict
	}
	probe, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return withMonitor(probe, socket, func(monitor *qmp) error {
		peer, err := liveMigrationMonitorPeer(monitor, unit.group)
		if err != nil {
			return err
		}
		if !input.Receiving && sourcePID != peer.Pid {
			return cluster.ErrOwnershipConflict
		}
		identity, err := loadLiveMigrationTLSIdentity(keys, input.Local, input.Receiving, peer.Pid)
		if err != nil {
			return err
		}
		return withLiveMigrationQEMUCredentials(runtime, identity, input.TLS, peer, func(credentials string) error {
			endpoint := liveMigrationEndpoint{incoming: input.Receiving, operationID: input.Local.Handoff.ID, credentials: credentials}
			if !input.Receiving {
				endpoint.destinationName = remote.DNSName()
			}
			return monitor.startLiveMigration(stream, endpoint)
		})
	})
}

func withLiveMigrationQEMUCredentials(runtime string, identity *LiveMigrationTLSIdentity, signed LiveMigrationTLSCertificate,
	peer *unix.Ucred, action func(string) error,
) (result error) {
	if err := checkLiveMigrationDirectory(runtime, 0711); err != nil {
		return err
	}
	request := identity.request
	credentials := liveMigrationCredentialPath(runtime, request.VM.Handoff, request.Receiving)
	if err := os.RemoveAll(credentials); err != nil {
		return err
	}
	if err := os.Mkdir(credentials, 0700); err != nil {
		return err
	}
	defer func() { result = errors.Join(result, os.RemoveAll(credentials)) }()
	if err := installLiveMigrationQEMUCredentials(credentials, identity, signed, peer); err != nil {
		return err
	}
	return action(credentials)
}

func installLiveMigrationQEMUCredentials(path string, identity *LiveMigrationTLSIdentity,
	signed LiveMigrationTLSCertificate, peer *unix.Ucred,
) error {
	directory, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer directory.Close()
	if err := identity.writeCredentials(directory, signed); err != nil {
		return err
	}
	role := "client"
	if identity.request.Receiving {
		role = "server"
	}
	for _, name := range []string{"ca-cert.pem", role + "-cert.pem", role + "-key.pem"} {
		name = filepath.Join(path, name)
		if err := os.Chmod(name, 0400); err != nil {
			return err
		}
		if err := os.Chown(name, int(peer.Uid), int(peer.Gid)); err != nil {
			return err
		}
	}
	return os.Chown(path, int(peer.Uid), int(peer.Gid))
}

func liveMigrationCredentialPath(directory string, move cluster.Handoff, receiving bool) string {
	return filepath.Join(directory, "qemu-"+liveMigrationTLSKeyName(move, receiving))
}

func clearLiveMigrationTransport(move cluster.Handoff, receiving bool) error {
	if !move.ValidForLiveMigration() {
		return cluster.ErrOwnershipConflict
	}
	if !receiving {
		if err := removeLiveMigrationSourceMirrorRecord(DefinitionsDir, move.ID); err != nil {
			return err
		}
	}
	if err := checkLiveMigrationDirectory(liveMigrationRuntimeDirectory, 0711); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.RemoveAll(liveMigrationCredentialPath(liveMigrationRuntimeDirectory, move, receiving)); err != nil {
		return err
	}
	if receiving {
		if err := clearLiveMigrationDiskOffer(move.ID); err != nil {
			return err
		}
	}
	return clearLiveMigrationTLSKey(liveMigrationKeyDirectory, move, receiving)
}

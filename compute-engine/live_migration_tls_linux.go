//go:build linux

package compute

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/cluster-engine"
)

const (
	liveMigrationRuntimeDirectory = "/run/bbhyper-migration"
	liveMigrationKeyDirectory     = liveMigrationRuntimeDirectory + "/keys"
)

type liveMigrationTLSKeyRecord struct {
	Request LiveMigrationTLSRequest `json:"request"`
	PID     int32                   `json:"pid"`
	Key     []byte                  `json:"key"`
}

// PrepareLiveMigrationTLS creates or reloads the key for the reserved local VM
// invocation. Only the public request is returned to the controller.
func PrepareLiveMigrationTLS(ctx context.Context, vm LiveMigrationVMRequest, receiving bool) (LiveMigrationTLSRequest, error) {
	var result LiveMigrationTLSRequest
	err := withAuthorizedLiveMigrationTLSEndpoint(ctx, vm, receiving, func(socket, unit string, sourcePID int32) error {
		if err := checkLiveMigrationDirectory(liveMigrationRuntimeDirectory, 0711); err != nil {
			return err
		}
		if err := os.Mkdir(liveMigrationKeyDirectory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		identity, err := prepareLiveMigrationTLSIdentity(ctx, liveMigrationKeyDirectory, vm, receiving, socket, unit, sourcePID)
		if err == nil {
			result = identity.Request()
		}
		return err
	})
	return result, err
}

func withAuthorizedLiveMigrationTLSEndpoint(ctx context.Context, vm LiveMigrationVMRequest, receiving bool,
	action func(string, string, int32) error,
) error {
	authorize := cluster.ConfirmHostLiveMigrationSourceReadiness
	if receiving {
		authorize = cluster.ConfirmHostLiveMigrationPreparation
	}
	return withLiveMigrationTLSEndpointAuthority(ctx, vm, receiving, authorize, action)
}

func withLiveMigrationTLSEndpointAuthority(ctx context.Context, vm LiveMigrationVMRequest, receiving bool,
	authorize func(context.Context, string, cluster.NodeBoot, cluster.Handoff) error,
	action func(string, string, int32) error,
) error {
	if !vm.Valid() {
		return cluster.ErrOwnershipConflict
	}
	preparation := LiveMigrationPreparation{Handoff: vm.Handoff, DefinitionRevision: vm.DefinitionRevision}
	return withAuthorizedLiveMigrationDefinition(ctx, preparation, authorize, func(d Definition, socket, unit string) error {
		var sourcePID int32
		if receiving {
			permit, err := readIncomingMigrationPermit(d, filepath.Dir(socket), vm.Invocation)
			if err != nil {
				return err
			}
			if permit != vm {
				return cluster.ErrOwnershipConflict
			}
		} else {
			var prepared liveMigrationSourceRecord
			if err := readPrivateJobRecord(DefinitionsDir, liveMigrationSourcePreparationName(vm.Handoff), &prepared); err != nil {
				return err
			}
			if prepared.Request != vm || prepared.PID <= 1 || !validLiveMigrationUnitGroup(prepared.Group, unit) {
				return cluster.ErrOwnershipConflict
			}
			sourcePID = prepared.PID
		}
		return action(socket, unit, sourcePID)
	})
}

func prepareLiveMigrationTLSIdentity(ctx context.Context, directory string, vm LiveMigrationVMRequest, receiving bool,
	socket, unitName string, sourcePID int32,
) (*LiveMigrationTLSIdentity, error) {
	if !vm.Valid() {
		return nil, cluster.ErrOwnershipConflict
	}
	if err := checkLiveMigrationDirectory(directory, 0700); err != nil {
		return nil, err
	}
	unit, err := readLiveMigrationUnit(ctx, unitName)
	if err != nil {
		return nil, err
	}
	if unit.state != "active" || unit.invocation != vm.Invocation || unit.pid <= 1 || !validLiveMigrationUnitGroup(unit.group, unitName) {
		return nil, cluster.ErrOwnershipConflict
	}
	var identity *LiveMigrationTLSIdentity
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	err = withMonitor(probe, socket, func(monitor *qmp) error {
		pid, err := liveMigrationMonitorPID(monitor, unit.group)
		if err != nil {
			return err
		}
		if !receiving && sourcePID != pid {
			return cluster.ErrOwnershipConflict
		}
		identity, err = loadLiveMigrationTLSIdentity(directory, vm, receiving, pid)
		if err == nil {
			return SyncDefinitions(directory)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		var runtime Status
		if err := monitor.call("query-status", &runtime); err != nil {
			return err
		}
		if receiving && (runtime.Running || runtime.State != "inmigrate") ||
			!receiving && (!runtime.Running || runtime.State != "running") {
			return cluster.ErrLiveMigrationNotReady
		}
		identity, err = NewLiveMigrationTLSIdentity(vm, receiving)
		if err != nil {
			return err
		}
		key, err := x509.MarshalPKCS8PrivateKey(identity.key)
		if err != nil {
			return err
		}
		defer clear(key)
		record := liveMigrationTLSKeyRecord{Request: identity.Request(), PID: pid, Key: key}
		return writePrivateJobRecord(directory, liveMigrationTLSKeyName(vm.Handoff, receiving), record)
	})
	if err != nil {
		return nil, err
	}
	return identity, nil
}

func loadLiveMigrationTLSIdentity(directory string, vm LiveMigrationVMRequest, receiving bool, pid int32) (*LiveMigrationTLSIdentity, error) {
	var record liveMigrationTLSKeyRecord
	if err := readPrivateJobRecord(directory, liveMigrationTLSKeyName(vm.Handoff, receiving), &record); err != nil {
		return nil, err
	}
	defer clear(record.Key)
	if record.PID != pid || pid <= 1 || record.Request.VM != vm || record.Request.Receiving != receiving {
		return nil, cluster.ErrOwnershipConflict
	}
	public, err := record.Request.publicKey()
	if err != nil {
		return nil, err
	}
	parsed, err := x509.ParsePKCS8PrivateKey(record.Key)
	key, ok := parsed.(*ecdsa.PrivateKey)
	if err != nil || !ok || !key.PublicKey.Equal(public) {
		return nil, ErrLiveMigrationTLSIdentity
	}
	return &LiveMigrationTLSIdentity{request: record.Request, key: key}, nil
}

func liveMigrationTLSKeyName(move cluster.Handoff, receiving bool) string {
	role := "source-"
	if receiving {
		role = "target-"
	}
	return role + move.Previous.VM.ID + "-" + move.ID + ".json"
}

func checkLiveMigrationDirectory(directory string, mode uint32) error {
	var info unix.Stat_t
	if err := unix.Lstat(directory, &info); err != nil {
		return err
	}
	if info.Uid != 0 || info.Mode != unix.S_IFDIR|mode {
		return ErrLiveMigrationTLSIdentity
	}
	return nil
}

func clearLiveMigrationTLSKey(directory string, move cluster.Handoff, receiving bool) error {
	if !move.ValidForLiveMigration() {
		return cluster.ErrOwnershipConflict
	}
	if err := checkLiveMigrationDirectory(directory, 0700); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.Remove(filepath.Join(directory, liveMigrationTLSKeyName(move, receiving))); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return SyncDefinitions(directory)
}

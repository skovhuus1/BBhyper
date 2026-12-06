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

const liveMigrationKeyDirectory = "/run/bbhyper-migration"

type liveMigrationTLSKeyRecord struct {
	Request LiveMigrationTLSRequest `json:"request"`
	PID     int32                   `json:"pid"`
	Key     []byte                  `json:"key"`
}

// PrepareLiveMigrationTLS creates or reloads the key for the reserved local VM
// invocation. Only the public request is returned to the controller.
func PrepareLiveMigrationTLS(ctx context.Context, vm LiveMigrationVMRequest, receiving bool) (LiveMigrationTLSRequest, error) {
	var result LiveMigrationTLSRequest
	if !vm.Valid() {
		return result, cluster.ErrOwnershipConflict
	}
	authorize := cluster.ConfirmHostLiveMigrationSourceReadiness
	if receiving {
		authorize = cluster.ConfirmHostLiveMigrationPreparation
	}
	preparation := LiveMigrationPreparation{Handoff: vm.Handoff, DefinitionRevision: vm.DefinitionRevision}
	err := withAuthorizedLiveMigrationDefinition(ctx, preparation, authorize, func(d Definition, socket, unit string) error {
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
		identity, err := prepareLiveMigrationTLSIdentity(ctx, liveMigrationKeyDirectory, vm, receiving, socket, unit, sourcePID)
		if err == nil {
			result = identity.Request()
		}
		return err
	})
	return result, err
}

func prepareLiveMigrationTLSIdentity(ctx context.Context, directory string, vm LiveMigrationVMRequest, receiving bool,
	socket, unitName string, sourcePID int32,
) (*LiveMigrationTLSIdentity, error) {
	if !vm.Valid() {
		return nil, cluster.ErrOwnershipConflict
	}
	if err := checkLiveMigrationKeyDirectory(directory); err != nil {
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

func checkLiveMigrationKeyDirectory(directory string) error {
	var info unix.Stat_t
	if err := unix.Lstat(directory, &info); err != nil {
		return err
	}
	if info.Uid != 0 || info.Mode != unix.S_IFDIR|0700 {
		return ErrLiveMigrationTLSIdentity
	}
	return nil
}

func clearLiveMigrationTLSKey(directory string, move cluster.Handoff, receiving bool) error {
	if !move.ValidForLiveMigration() {
		return cluster.ErrOwnershipConflict
	}
	if err := checkLiveMigrationKeyDirectory(directory); err != nil {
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

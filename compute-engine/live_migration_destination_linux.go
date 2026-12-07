//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/storage-engine"
)

var (
	ErrLiveMigrationDestination       = errors.New("the live migration destination could not be activated")
	ErrLiveMigrationActivationUnknown = errors.New("the receiving VM activation was issued but its outcome is still unconfirmed")
)

type liveMigrationDestinationRecord struct {
	Request   LiveMigrationVMRequest `json:"request"`
	Group     string                 `json:"group"`
	PID       int32                  `json:"pid"`
	Confirmed bool                   `json:"confirmed,omitempty"`
}

// ActivateLiveMigrationDestination adopts a staged VM after quorum confirms
// source fencing. It resumes the same receiving QEMU instead of starting another
// process with the new owner's claim.
func ActivateLiveMigrationDestination(ctx context.Context, input LiveMigrationVMRequest) (LiveMigrationActivation, error) {
	if os.Geteuid() != 0 || !input.Valid() {
		return LiveMigrationActivation{}, ErrLiveMigrationDestination
	}
	node, err := localOwnershipNode()
	if err != nil {
		return LiveMigrationActivation{}, err
	}
	move := input.Handoff
	vm := move.Previous.VM.ID
	stage := "lock"
	var result LiveMigrationActivation
	err = WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		stage = "check-reservation"
		if !input.usesReservedDisk() {
			if err := checkNoLiveMigrationDiskReservation(DefinitionsDir, vm); err != nil {
				return err
			}
		}
		stage = "read-ownership"
		claim, err := cluster.ReadHostLiveMigrationDestination(ctx, ownershipDirectory, node, move)
		if err != nil {
			return err
		}
		stage = "read-definition"
		current, err := Load(DefinitionsDir, vm)
		if err != nil {
			return err
		}
		var diskAdoption liveMigrationDiskAdoption
		var adopted Definition
		original := current
		original.Ownership = move.Previous
		stage = "plan-adoption"
		if input.usesReservedDisk() {
			diskAdoption, err = planLiveMigrationDiskAdoption(DefinitionsDir, current, input, claim)
			if err != nil {
				return err
			}
			original, adopted = diskAdoption.Source, diskAdoption.Target
		} else {
			adopted, err = failoverDefinition(current, move, claim, input.DefinitionRevision)
			if err != nil {
				return err
			}
		}
		stage = "verify-host-layout"
		if err := verifyFailoverHostLayout(adopted); err != nil {
			return err
		}
		adopt := func(monitor *qmp) error {
			stage = "read-incoming-permit"
			permit, err := readIncomingMigrationPermit(original, filepath.Dir(SocketPath(vm)), input.Invocation)
			if err != nil {
				return err
			}
			if permit != input {
				return ErrLiveMigrationDestination
			}
			disk := systemDiskLocation{volume: adopted.ZFSVolume.VolumeGUID}
			stage = "verify-qemu-disk"
			if _, _, err := managedSystemDisk(monitor, disk); err != nil {
				return err
			}
			if input.usesReservedDisk() {
				stage = "check-disk-export"
				receiverDisk, err := diskAdoption.Record.Reservation.receiverDisk(monitor)
				if err != nil {
					return err
				}
				if exported, err := receiverDisk.exported(monitor); err != nil || exported {
					return errors.Join(ErrLiveMigrationDestination, err)
				}
				return diskAdoption.commit(ctx, DefinitionsDir, current, func(name string) { stage = name })
			}
			stage = "write-definition"
			if current.Ownership == adopted.Ownership {
				return SyncDefinitions(DefinitionsDir)
			}
			return CommitEdit(DefinitionsDir, adopted)
		}
		stage = "check-receiver"
		advance := func(next string) { stage = next }
		if err := resumeLiveMigrationDestination(ctx, input, DefinitionsDir, SocketPath(vm),
			"bbhyper-vm@"+vm+".service", adopt, advance); err != nil {
			return err
		}
		stage = "remove-intent"
		if err := removeIncomingMigrationIntent(DefinitionsDir, LiveMigrationPreparation{
			Handoff: input.Handoff, DefinitionRevision: input.DefinitionRevision,
		}); err != nil {
			return err
		}
		stage = "clear-transport"
		if err := clearLiveMigrationTransport(move, true); err != nil {
			return err
		}
		if input.usesReservedDisk() {
			stage = "remove-reservation"
			if err := diskAdoption.removeReservation(DefinitionsDir); err != nil {
				return err
			}
		}
		result = LiveMigrationActivation{HandoffID: move.ID, Invocation: input.Invocation, Ownership: claim, Revision: adopted.Revision()}
		return nil
	})
	if err != nil {
		slog.Warn("Live migration destination activation failed", "handoff", move.ID, "vm", vm,
			"stage", stage, "cause", liveMigrationActivationCause(err))
		return LiveMigrationActivation{}, fmt.Errorf("%w: %w", ErrLiveMigrationDestination, err)
	}
	return result, nil
}

// Only report fixed categories. Quorum and transport errors may contain local paths or details.
func liveMigrationActivationCause(err error) string {
	var rejected qmpRejection
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		return "deadline"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, os.ErrNotExist):
		return "missing"
	case errors.Is(err, os.ErrPermission):
		return "permission"
	case errors.Is(err, io.EOF):
		return "connection-closed"
	case errors.As(err, &rejected):
		return "qmp-rejected"
	case errors.Is(err, storage.ErrVMVolumeChanged):
		return "volume-identity"
	case errors.Is(err, storage.ErrVMVolumeNotFound):
		return "volume-missing"
	case errors.Is(err, storage.ErrZFSUnavailable):
		return "zfs-unavailable"
	case errors.Is(err, storage.ErrZFSUnconfirmed):
		return "zfs-unconfirmed"
	case errors.Is(err, cluster.ErrOwnershipConflict):
		return "ownership"
	case errors.Is(err, ErrLiveMigrationActivationUnknown):
		return "unconfirmed"
	case errors.Is(err, ErrLiveMigrationDestination):
		return "mismatch"
	default:
		return fmt.Sprintf("%T", err)
	}
}

// resumeLiveMigrationDestination records the authorization before issuing cont.
// A retry can confirm the same running process, but must never start that
// invocation again after a later shutdown or pause.
func resumeLiveMigrationDestination(ctx context.Context, input LiveMigrationVMRequest, journal, socket, unitName string,
	adopt func(*qmp) error, stage func(string),
) error {
	if !input.Valid() || !trustedLiveMigrationJournal(journal) {
		return ErrLiveMigrationDestination
	}
	name := ".live-destination-" + input.Handoff.Previous.VM.ID + "-" + input.Handoff.ID + ".json"
	var record liveMigrationDestinationRecord
	err := readPrivateJobRecord(journal, name, &record)
	switch {
	case err == nil:
		if record.Request != input || record.PID <= 1 || !validLiveMigrationUnitGroup(record.Group, unitName) {
			return ErrLiveMigrationDestination
		}
		if record.Confirmed {
			return nil
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return err
	}
	initial := record.PID == 0
	if initial {
		err := withLiveMigrationDestinationMonitor(ctx, input, socket, unitName,
			func(monitor *qmp, observed liveMigrationDestinationRecord, runtime Status) error {
				if !pausedLiveMigrationDestination(runtime) {
					return ErrLiveMigrationDestination
				}
				if err := adopt(monitor); err != nil {
					return err
				}
				record = observed
				return nil
			})
		if err != nil {
			return err
		}
	}
	// ZFS adoption and durable writes can outlive the monitor that checked the
	// staged disk. Reconnect and verify the same paused invocation before
	// committing to QEMU activation.
	stage("recheck-receiver")
	return withLiveMigrationDestinationMonitor(ctx, input, socket, unitName,
		func(monitor *qmp, observed liveMigrationDestinationRecord, runtime Status) error {
			if record.Group != observed.Group || record.PID != observed.PID {
				return ErrLiveMigrationDestination
			}
			if initial {
				if !pausedLiveMigrationDestination(runtime) {
					return ErrLiveMigrationDestination
				}
				stage("record-activation")
				if err := writePrivateJobRecord(journal, name, record); err != nil {
					return err
				}
				stage("resume-receiver")
				if err := monitor.call("cont", nil); err != nil {
					return fmt.Errorf("%w: %w", ErrLiveMigrationActivationUnknown, err)
				}
				if err := monitor.call("query-status", &runtime); err != nil {
					return fmt.Errorf("%w: %w", ErrLiveMigrationActivationUnknown, err)
				}
			}
			stage("confirm-receiver")
			if !runtime.Running || runtime.State != "running" {
				return ErrLiveMigrationActivationUnknown
			}
			record.Confirmed = true
			stage("save-confirmation")
			return savePrivateJobRecord(journal, name, record, true)
		})
}

func pausedLiveMigrationDestination(runtime Status) bool {
	return !runtime.Running && (runtime.State == "paused" || runtime.State == "prelaunch")
}

func withLiveMigrationDestinationMonitor(ctx context.Context, input LiveMigrationVMRequest, socket, unitName string,
	action func(*qmp, liveMigrationDestinationRecord, Status) error,
) error {
	unit, err := readLiveMigrationUnit(ctx, unitName)
	if err != nil {
		return err
	}
	if unit.state != "active" || unit.invocation != input.Invocation || unit.pid <= 1 ||
		!validLiveMigrationUnitGroup(unit.group, unitName) {
		return ErrLiveMigrationDestination
	}
	return withMonitor(ctx, socket, func(monitor *qmp) error {
		pid, err := liveMigrationMonitorPID(monitor, unit.group)
		if err != nil {
			return err
		}
		var runtime Status
		var migration struct {
			Status string `json:"status"`
		}
		if err := monitor.call("query-status", &runtime); err != nil {
			return err
		}
		if err := monitor.call("query-migrate", &migration); err != nil {
			return err
		}
		identity, err := qemuMigrationTLSIdentity(monitor)
		if err != nil {
			return err
		}
		if migration.Status != "completed" || identity != liveMigrationTLSPrefix+input.Handoff.ID {
			return ErrLiveMigrationDestination
		}
		return action(monitor, liveMigrationDestinationRecord{Request: input, Group: unit.group, PID: pid}, runtime)
	})
}

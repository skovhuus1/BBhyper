//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"os"

	"filippo.io/age"
	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
	"virtualization-platform/storage-engine"
)

type ArchivedVMRegistration struct {
	VMID              string              `json:"vmId"`
	Name              string              `json:"name"`
	SourceNode        string              `json:"sourceNode"`
	Volume            storage.VMVolumeRef `json:"volume,omitzero"`
	Dataset           string              `json:"dataset,omitempty"`
	LocalDiskIdentity string              `json:"localDiskIdentity,omitempty"`
	SnapshotGUIDs     map[string]string   `json:"snapshotGuids,omitempty"`
	ManagedSnapshots  map[string]string   `json:"managedSnapshots,omitempty"`
	State             string              `json:"state"`
}

// RecoverArchivedVM verifies the backup before trusting any of its settings.
// The caller confirms the old host is stopped and explicitly chooses to register.
func RecoverArchivedVM(ctx context.Context, archive, digest, vmID, sourceNode string, apply bool, identities ...age.Identity) (ArchivedVMRegistration, error) {
	if os.Geteuid() != 0 || !ValidID(vmID) || !ValidID(sourceNode) {
		return ArchivedVMRegistration{}, errors.New("VM recovery requires root and valid VM and source-node IDs")
	}
	receipt, raw, err := backup.ReadPlatformVMDefinition(ctx, archive, digest, vmID, identities...)
	if err != nil {
		return ArchivedVMRegistration{}, err
	}
	if receipt.Node != sourceNode {
		return ArchivedVMRegistration{}, errors.New("the selected source node does not match the verified archive")
	}
	vm, err := decodeDefinition(raw.Config, vmID)
	if err != nil {
		return ArchivedVMRegistration{}, err
	}
	if vm.ZFSVolume.Valid() && !ZFSSystemDiskReady() {
		return ArchivedVMRegistration{}, errors.New("this host cannot run guests on OpenZFS volumes")
	}
	return registerArchivedVM(ctx, DefinitionsDir, "/var/lib", vm, sourceNode, raw.LocalDiskIdentity, apply)
}

func registerArchivedVM(ctx context.Context, definitions, state string, vm Definition, sourceNode, diskIdentity string, apply bool) (ArchivedVMRegistration, error) {
	if vm.Clustered() {
		return ArchivedVMRegistration{}, ErrVMOwnership
	}
	if !vm.ZFSVolume.Valid() && !ValidMediaDigest(diskIdentity) {
		return ArchivedVMRegistration{}, errors.New("the archive has no verified identity for the original local system disk")
	}
	if vm.UbuntuAutoinstall && vm.FinishedInstallation == (ISOAttachment{}) {
		return ArchivedVMRegistration{}, errors.New("the archived VM has an unfinished automated installation")
	}

	vm.StartPolicy.Autostart = false
	result := ArchivedVMRegistration{
		VMID: vm.ID, Name: vm.Name, SourceNode: sourceNode, Volume: vm.ZFSVolume,
	}
	err := WithDefinitionLock(ctx, definitions, apply, func() error {
		present, err := checkArchivedVMRegistration(ctx, definitions, vm)
		if err != nil {
			return err
		}
		layout, err := InspectVMState(state, vm.ID)
		if err != nil {
			return err
		}
		source, err := openStoppedVMSource(ctx, vm, layout, nil)
		if err != nil {
			return err
		}
		defer source.close()

		readOnly, err := describeArchivedDisk(ctx, vm, source.disk, diskIdentity, &result)
		if err != nil {
			return err
		}
		switch {
		case present:
			if apply {
				if err := SyncDefinitions(definitions); err != nil {
					return err
				}
			}
			result.State = "already-registered"
		case readOnly && apply:
			return errors.New("mount or import the original VM storage read-write before registering the VM")
		case readOnly:
			result.State = "read-only"
		case !apply:
			result.State = "ready"
		default:
			if err := Save(definitions, vm); err != nil {
				return err
			}
			result.State = "registered"
		}
		return nil
	})
	if err != nil {
		return ArchivedVMRegistration{}, err
	}
	return result, nil
}

func describeArchivedDisk(ctx context.Context, vm Definition, disk openDiskImport, expected string, result *ArchivedVMRegistration) (bool, error) {
	if vm.ZFSVolume.Valid() {
		volume, err := archivedRecoveryVolume(ctx, vm)
		if err != nil {
			return false, err
		}
		result.Dataset = volume.Dataset
		result.SnapshotGUIDs, err = storage.ReadVMRecoverySnapshots(ctx, vm.ID, vm.ZFSVolume)
		return volume.ReadOnly, err
	}
	current, err := storage.LocalDiskIdentity(ctx, disk.file)
	if err != nil {
		return false, err
	}
	if current != expected {
		return false, errors.New("the local disk is not the original file recorded in the verified archive")
	}
	snapshots, err := readQCOW2SnapshotTable(ctx, disk.file, disk.info.Size, vm.SystemDiskBytes())
	if err != nil {
		return false, err
	}
	result.LocalDiskIdentity = current
	result.ManagedSnapshots = make(map[string]string, len(snapshots))
	for _, snapshot := range snapshots {
		if result.ManagedSnapshots[snapshot.Name] != "" {
			return false, errors.New("the original disk has ambiguous managed snapshots")
		}
		result.ManagedSnapshots[snapshot.Name] = snapshot.ID
	}
	var info unix.Statfs_t
	if err := unix.Fstatfs(int(disk.file.Fd()), &info); err != nil {
		return false, err
	}
	var after unix.Stat_t
	if err := unix.Fstat(int(disk.file.Fd()), &after); err != nil {
		return false, err
	}
	if importDiskRevision(after) != importDiskRevision(disk.info) {
		return false, ErrBackupSourceChanged
	}
	return info.Flags&unix.ST_RDONLY != 0, nil
}

func checkArchivedVMRegistration(ctx context.Context, definitions string, vm Definition) (bool, error) {
	retired, err := DefinitionRetired(definitions, vm.ID)
	if err != nil {
		return false, err
	}
	if retired {
		return false, ErrVMRetired
	}
	if err := EnsureVMStorageMoveIdle(definitions, vm.ID); err != nil {
		return false, err
	}
	power, err := PowerState(ctx, vm.ID)
	if err != nil {
		return false, err
	}
	if power != "stopped" {
		return false, ErrPowerState
	}
	current, err := Load(definitions, vm.ID)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if current.Revision() != vm.Revision() {
		return false, errors.New("the destination already has a different definition for this VM")
	}
	return true, nil
}

func archivedRecoveryVolume(ctx context.Context, vm Definition) (storage.RecoveryVMVolume, error) {
	volumes, state := storage.ObserveVMRecoveryVolumes(ctx)
	if state != "available" {
		return storage.RecoveryVMVolume{}, storage.ErrZFSUnavailable
	}
	for _, volume := range volumes {
		if volume.Ref != vm.ZFSVolume || volume.VMID != vm.ID {
			continue
		}
		if volume.SizeBytes != vm.SystemDiskBytes() || volume.MigrationRecord {
			return storage.RecoveryVMVolume{}, fmt.Errorf("%w: capacity mismatch or a storage migration record requires manual review", storage.ErrVMVolumeChanged)
		}
		return volume, nil
	}
	return storage.RecoveryVMVolume{}, storage.ErrVMVolumeNotFound
}

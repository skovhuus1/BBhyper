//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

var (
	errBackupTargetChanged   = errors.New("the approved VM revision changed")
	errBackupTargetLayout    = errors.New("replacement requires a stopped standalone VM with managed disks and no snapshots")
	errBackupTargetProtected = errors.New("the target VM is protected from deletion")
)

// BackupReplacementTarget identifies the existing VM the administrator can approve.
type BackupReplacementTarget struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Revision         string `json:"revision"`
	ZFSPoolGUID      string `json:"zfsPoolGuid,omitempty"`
	MountedDataDisks bool   `json:"mountedDataDisks,omitempty"`
}

func ReadBackupReplacementTarget(ctx context.Context, id string) (BackupReplacementTarget, error) {
	var target BackupReplacementTarget
	err := WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		if err := EnsureVMStorageMoveIdle(DefinitionsDir, id); err != nil {
			return err
		}
		vm, err := Load(DefinitionsDir, id)
		if err != nil {
			return err
		}
		if err := checkBackupReplacementTarget(ctx, vm, "/var/lib", PowerState); err != nil {
			return err
		}
		target = BackupReplacementTarget{ID: id, Name: vm.Name, Revision: vm.Revision(), ZFSPoolGUID: vm.ZFSVolume.PoolGUID,
			MountedDataDisks: vm.HasMountedDataDisks()}
		return nil
	})
	return target, err
}

// ResumeBackupReplacement publishes an already verified staging tree without
// reopening the backup repository. The original approval identifies the journal.
func ResumeBackupReplacement(ctx context.Context, id, revision string) (Definition, error) {
	return resumeBackupReplacement(ctx, id, revision, "")
}

func resumeBackupReplacement(ctx context.Context, id, revision, expected string) (Definition, error) {
	if !ValidID(id) || !ValidMediaDigest(revision) {
		return Definition{}, errBackupTargetChanged
	}
	private := "/var/lib/private"
	if err := requirePrivateVMStateRoot(private); err != nil {
		return Definition{}, err
	}
	var result Definition
	err := WithDefinitionLock(ctx, private, true, func() error {
		return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
			var journal backupReplacement
			err := readPrivateJobRecord(DefinitionsDir, backupReplacementName(id), &journal)
			if errors.Is(err, os.ErrNotExist) {
				result, err = completedBackupReplacement(ctx, DefinitionsDir, private, id, revision, expected)
				return err
			}
			if err != nil {
				return err
			}
			if expected != "" && journal.Request != expected {
				return ErrVMBackupReplacementInProgress
			}
			if journal.PreviousRevision != revision {
				return errBackupTargetChanged
			}
			guest, stage := backupReplacementPaths(private, id)
			result, err = finishBackupReplacement(ctx, id, DefinitionsDir, guest, stage, journal, PowerState)
			return err
		})
	})
	return result, err
}

func backupReplacementPaths(private, id string) (guest, stage string) {
	return filepath.Join(private, "bbhyper-guest-"+id), filepath.Join(private, ".bbhyper-restore-replace-"+id)
}

func backupReplacementDirectoryID(path string) (uint64, error) {
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		return 0, &os.PathError{Op: "lstat", Path: path, Err: err}
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR || stat.Mode&0077 != 0 {
		return 0, ErrVMStateLayout
	}
	return stat.Ino, nil
}

// A local state tree must stay within its parent mount, including when an
// interrupted replacement cleans the old files after a host restart.
func checkBackupReplacementMounts(path string) error {
	var parent unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, filepath.Dir(path), unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &parent); err != nil {
		return err
	}
	return filepath.WalkDir(path, func(child string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		var item unix.Statx_t
		if err := unix.Statx(unix.AT_FDCWD, child, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &item); err != nil {
			return err
		}
		if item.Mask&unix.STATX_MNT_ID == 0 || parent.Mask&unix.STATX_MNT_ID == 0 || item.Mnt_id != parent.Mnt_id {
			return ErrVMStateLayout
		}
		return nil
	})
}

// The definition and VM state are published separately. This journal fences
// VM startup between those writes and identifies both sides of the exchange
// after an interruption, including one immediately after rename.
type backupReplacement struct {
	Request            string
	PreviousRevision   string
	RestoredRevision   string
	Previous           uint64
	Restored           uint64
	OldVolume          storage.VMVolumeRef     `json:",omitzero"`
	NewVolume          storage.VMVolumeRef     `json:",omitzero"`
	MountedRetirements []mountedDataRetirement `json:",omitempty"`
}

func backupReplacementName(id string) string { return ".backup-replace-" + id + ".json" }

func completedBackupReplacementName(id string) string {
	return ".backup-replaced-" + id + ".json"
}

func completedBackupReplacement(ctx context.Context, definitions, private, id, revision, expected string) (Definition, error) {
	var journal backupReplacement
	if err := readPrivateJobRecord(definitions, completedBackupReplacementName(id), &journal); err != nil {
		return Definition{}, err
	}
	if expected != "" && journal.Request != expected {
		return Definition{}, os.ErrNotExist
	}
	current, err := Load(definitions, id)
	if err != nil {
		return Definition{}, err
	}
	if journal.PreviousRevision != revision || !ValidMediaDigest(journal.Request) {
		return Definition{}, errBackupTargetChanged
	}
	if err := verifyMountedVMDataDisks(ctx, current); err != nil {
		return Definition{}, err
	}
	guest, _ := backupReplacementPaths(private, id)
	if journal.NewVolume.Valid() {
		if current.ZFSVolume != journal.NewVolume {
			return Definition{}, errBackupTargetChanged
		}
		machine, err := readVMProvisionReceipt(ctx, guest, id, journal.Request, journal.NewVolume.PoolGUID)
		if err != nil {
			return Definition{}, err
		}
		if expected != "" {
			return machine, nil
		}
		return current, nil
	}
	if current.ImportedDisk.Request != journal.Request {
		return Definition{}, errBackupTargetChanged
	}
	if err := validateImportedDisk(guest, current); err != nil {
		return Definition{}, err
	}
	if expected != "" {
		return readImportedDiskReceipt(guest, id, journal.Request)
	}
	return current, nil
}

func checkBackupReplacementTarget(ctx context.Context, vm Definition, state string, power func(context.Context, string) (string, error)) error {
	return checkReplacementTarget(ctx, vm, state, power, checkReplaceableBackupDisk)
}

func checkReplacementTarget(ctx context.Context, vm Definition, state string, power func(context.Context, string) (string, error),
	checkSystem func(context.Context, openDiskImport, uint64) error) error {
	switch {
	case vm.Protection.Delete:
		return errBackupTargetProtected
	case vm.Clustered(), vm.UbuntuAutoinstall, vm.SystemDiskStorageID != "", vm.HasMountedDataDisks() && !mountedVMDataReady():
		return errBackupTargetLayout
	}
	if err := requireBackupReplacementStopped(ctx, vm.ID, power, false); err != nil {
		return err
	}
	layout, err := InspectVMState(state, vm.ID)
	if err != nil {
		return err
	}
	if layout.Directory && layout.directoryPath != filepath.Join(state, "private", "bbhyper-guest-"+vm.ID) {
		return errBackupTargetLayout
	}
	if vm.ZFSVolume.Valid() {
		if !VMRestoreZFSReady() || layout.Disk {
			return errBackupTargetLayout
		}
		if err := storage.CheckVMVolumeDeletion(ctx, vm.ID, vm.ZFSVolume, vm.SystemDiskBytes()); err != nil {
			return err
		}
	} else if !layout.Disk {
		return errBackupTargetLayout
	}
	if layout.Directory {
		if err := checkBackupReplacementMounts(layout.directoryPath); err != nil {
			return err
		}
	}
	disks, err := openStoppedVMSource(ctx, vm, layout, nil)
	if err != nil {
		return err
	}
	defer disks.close()
	if !vm.ZFSVolume.Valid() {
		if err := checkSystem(ctx, disks.disk, vm.SystemDiskBytes()); err != nil {
			return err
		}
	}
	for _, disk := range vm.DataDisks {
		if disk == (VMDataDisk{}) {
			continue
		}
		for _, file := range disks.files {
			if file.name == disk.fileName() {
				if err := checkReplaceableBackupDisk(ctx, diskConverterInput(file.file, file.info), disk.SizeGiB<<30); err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}

func checkReplaceableBackupDisk(ctx context.Context, disk openDiskImport, expected uint64) error {
	image, err := inspectBackupQCOW2(ctx, disk)
	if err != nil {
		return err
	}
	if !image.supportsGrowth() || image.VirtualSize != expected {
		return errBackupTargetLayout
	}
	return nil
}

func requireBackupReplacementStopped(ctx context.Context, id string, power func(context.Context, string) (string, error), recovery bool) error {
	status, err := power(ctx, id)
	if err != nil {
		return err
	}
	if status != "stopped" && !(recovery && status == "failed") {
		return ErrPowerState
	}
	return nil
}

func replaceVMFromBackup(ctx context.Context, vm Definition, request, approved, confirmedName, definitions, state, groups string,
	power func(context.Context, string) (string, error), build func(string, Definition, mountedDataTargets) (DiskConversion, error),
) (Definition, error) {
	return replaceVMChecked(ctx, vm, request, approved, confirmedName, definitions, state, groups, power, build, checkBackupReplacementTarget)
}

func replaceVMChecked(ctx context.Context, vm Definition, request, approved, confirmedName, definitions, state, groups string,
	power func(context.Context, string) (string, error), build func(string, Definition, mountedDataTargets) (DiskConversion, error),
	checkTarget func(context.Context, Definition, string, func(context.Context, string) (string, error)) error,
) (Definition, error) {
	private := filepath.Join(state, "private")
	if err := requirePrivateVMStateRoot(private); err != nil {
		return Definition{}, err
	}
	id := vm.ID
	guest, stage := backupReplacementPaths(private, id)
	journalName := backupReplacementName(id)
	var result Definition
	err := WithDefinitionLock(ctx, private, true, func() (err error) {
		var current Definition
		var journal backupReplacement
		err = WithDefinitionLock(ctx, definitions, true, func() error {
			var err error
			current, err = Load(definitions, id)
			if err != nil {
				return err
			}
			err = readPrivateJobRecord(definitions, journalName, &journal)
			if err == nil {
				if journal.Request != request || journal.PreviousRevision != approved {
					return ErrVMBackupReplacementInProgress
				}
				return nil
			}
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if current.ImportedDisk.Request == request {
				if err := validateImportedDisk(guest, current); err != nil {
					return err
				}
				if err := verifyMountedVMDataDisks(ctx, current); err != nil {
					return err
				}
				result = current
				return nil
			}
			if current.ZFSVolume.Valid() {
				result, err = completedBackupReplacement(ctx, definitions, private, id, approved, request)
				if !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
			if current.Revision() != approved || (confirmedName != "" && strings.TrimSpace(current.Name) != confirmedName) {
				return errBackupTargetChanged
			}
			if err := EnsureVMStorageMoveIdle(definitions, id); err != nil {
				return err
			}
			return checkTarget(ctx, current, state, power)
		})
		if err != nil || result.ID != "" {
			return err
		}
		if journal.Request != "" {
			return WithDefinitionLock(ctx, definitions, true, func() error {
				result, err = finishBackupReplacement(ctx, id, definitions, guest, stage, journal, power)
				return err
			})
		}
		vm.Name = current.Name
		vm.Protection = current.Protection
		vm.StartPolicy = current.StartPolicy
		vm.DataDisks = replacementDataPlacement(vm.DataDisks, current.DataDisks, request)
		mounted, err := prepareMountedDataTargets(ctx, vm, request)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, mounted.close()) }()
		buildDisks := func(stage string) (DiskConversion, error) {
			return build(stage, vm, mounted)
		}
		var machine Definition
		if current.ZFSVolume.Valid() {
			machine, err = stageBackupReplacementVolume(ctx, vm, current, request, stage, buildDisks)
		} else {
			machine, err = stageImportedDisk(vm, request, stage, buildDisks)
		}
		if err != nil {
			return err
		}
		publish := func() error {
			return WithDefinitionLock(ctx, definitions, true, func() error {
				current, err := Load(definitions, id)
				if err != nil {
					return err
				}
				if current.Revision() != approved {
					return errBackupTargetChanged
				}
				if err := EnsureVMStorageMoveIdle(definitions, id); err != nil {
					return err
				}
				if err := checkTarget(ctx, current, state, power); err != nil {
					return err
				}
				oldID, err := backupReplacementDirectoryID(guest)
				if errors.Is(err, os.ErrNotExist) && current.ZFSVolume.Valid() {
					if err := os.Mkdir(guest, 0700); err != nil {
						return err
					}
					oldID, err = backupReplacementDirectoryID(guest)
				}
				if err != nil {
					return err
				}
				newID, err := backupReplacementDirectoryID(stage)
				if err != nil {
					return err
				}
				if oldID == newID {
					return ErrVMStateLayout
				}
				retirements, err := captureMountedDataRetirements(ctx, current)
				if err != nil {
					return err
				}
				if err := mounted.publish(ctx, machine); err != nil {
					return err
				}
				if err := verifyMountedVMDataDisks(ctx, machine); err != nil {
					return err
				}
				journal = backupReplacement{Request: request, PreviousRevision: approved, RestoredRevision: machine.Revision(),
					Previous: oldID, Restored: newID, OldVolume: current.ZFSVolume, NewVolume: machine.ZFSVolume,
					MountedRetirements: retirements}
				// Persist the staged directory name before arming recovery.
				if err := SyncDefinitions(private); err != nil {
					return err
				}
				if err := writePrivateJobRecord(definitions, journalName, journal); err != nil {
					return err
				}
				result, err = finishBackupReplacement(ctx, id, definitions, guest, stage, journal, power)
				return err
			})
		}
		if vm.HasConnectedNetworkAdapters() {
			err = network.WithGroupLock(ctx, groups, func() error {
				if err := vm.CheckNetworkGroups(groups); err != nil {
					return err
				}
				return publish()
			})
		} else {
			err = publish()
		}
		// Once the journal exists, only recovery may remove either directory.
		if err != nil {
			if _, inspectErr := os.Lstat(filepath.Join(definitions, journalName)); errors.Is(inspectErr, os.ErrNotExist) {
				err = errors.Join(err, os.RemoveAll(stage))
				if machine.HasMountedDataDisks() {
					err = errors.Join(err, discardUnpublishedMountedData(ctx, machine, request))
				}
				if machine.ZFSVolume.Valid() {
					err = errors.Join(err, discardPreparedReplacementVolume(ctx, machine, request))
				}
			}
		}
		return err
	})
	return result, err
}

func finishBackupReplacement(ctx context.Context, id, definitions, guest, stage string, journal backupReplacement,
	power func(context.Context, string) (string, error),
) (Definition, error) {
	if !ValidMediaDigest(journal.Request) || !ValidMediaDigest(journal.PreviousRevision) || !ValidMediaDigest(journal.RestoredRevision) ||
		journal.Previous == 0 || journal.Restored == 0 || journal.Previous == journal.Restored ||
		(journal.NewVolume != (storage.VMVolumeRef{}) || journal.OldVolume != (storage.VMVolumeRef{})) &&
			(!journal.NewVolume.Valid() || !journal.OldVolume.Valid() || journal.NewVolume == journal.OldVolume) {
		return Definition{}, ErrVMStateLayout
	}
	if err := requireBackupReplacementStopped(ctx, id, power, true); err != nil {
		return Definition{}, err
	}
	current, err := Load(definitions, id)
	if err != nil {
		return Definition{}, err
	}
	revision := current.Revision()
	guestID, err := backupReplacementDirectoryID(guest)
	if err != nil {
		return Definition{}, err
	}
	stageID, stageErr := backupReplacementDirectoryID(stage)
	committed := revision == journal.RestoredRevision
	prepared := guest
	switch {
	case !committed && revision != journal.PreviousRevision:
		return Definition{}, errBackupTargetChanged
	case !committed && stageErr == nil && guestID == journal.Previous && stageID == journal.Restored:
		prepared = stage
	case guestID == journal.Restored && (stageID == journal.Previous || (committed && errors.Is(stageErr, os.ErrNotExist))):
	default:
		return Definition{}, errors.Join(ErrVMStateLayout, stageErr)
	}
	var machine Definition
	if journal.NewVolume.Valid() {
		machine, err = readRestoreVolumeDefinition(prepared, id, journal.NewVolume.PoolGUID)
		if err != nil || machine.ZFSVolume != journal.NewVolume {
			return Definition{}, errors.Join(ErrVMStateLayout, err)
		}
	} else {
		machine, err = readImportedDiskReceipt(prepared, id, journal.Request)
	}
	if err != nil || machine.Revision() != journal.RestoredRevision {
		return Definition{}, errors.Join(ErrVMStateLayout, err)
	}
	if err := validateMountedDataRetirements(journal, current, machine, committed); err != nil {
		return Definition{}, err
	}
	if err := verifyMountedVMDataDisks(ctx, machine); err != nil {
		return Definition{}, err
	}
	if !committed && len(journal.MountedRetirements) != 0 {
		observed, err := captureMountedDataRetirements(ctx, current)
		if err != nil || !slices.Equal(observed, journal.MountedRetirements) {
			return Definition{}, errors.Join(ErrVMStateLayout, err)
		}
	}
	if prepared == stage {
		if err := checkBackupReplacementMounts(guest); err != nil {
			return Definition{}, err
		}
		if err := checkBackupReplacementMounts(stage); err != nil {
			return Definition{}, err
		}
	}
	if journal.NewVolume.Valid() {
		if err := storage.PublishVMReplacementVolume(ctx, id, journal.OldVolume, journal.NewVolume, journal.Request, committed); err != nil {
			return Definition{}, err
		}
	}
	if prepared == stage {
		if err := unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, guest, unix.RENAME_EXCHANGE); err != nil {
			if journal.NewVolume.Valid() || len(journal.MountedRetirements) != 0 {
				return Definition{}, fmt.Errorf("recover pending guest state exchange: %w", err)
			}
			// Linux did not exchange either path. Release the VM with its original state.
			return Definition{}, errors.Join(fmt.Errorf("exchange guest state: %w", err), clearBackupReplacement(definitions, id))
		}
	}
	private := filepath.Dir(guest)
	if err := SyncDefinitions(private); err != nil {
		return Definition{}, err
	}
	if !committed {
		if err := writeDefinition(definitions, machine, true); err != nil {
			return Definition{}, err
		}
	} else if err := SyncDefinitions(definitions); err != nil {
		return Definition{}, err
	}
	if err := releaseMountedDataRetirements(ctx, id, journal.MountedRetirements); err != nil {
		return Definition{}, err
	}
	if journal.NewVolume.Valid() {
		if err := storage.ReleaseReplacedVMVolume(ctx, id, journal.OldVolume, journal.NewVolume, journal.Request); err != nil {
			return Definition{}, err
		}
	}
	if stageErr == nil {
		if err := checkBackupReplacementMounts(stage); err != nil {
			return Definition{}, err
		}
		if err := os.RemoveAll(stage); err != nil {
			return Definition{}, err
		}
	}
	if err := SyncDefinitions(private); err != nil {
		return Definition{}, err
	}
	if err := os.Rename(filepath.Join(definitions, backupReplacementName(id)), filepath.Join(definitions, completedBackupReplacementName(id))); err != nil {
		return Definition{}, err
	}
	return machine, SyncDefinitions(definitions)
}

func clearBackupReplacement(definitions, id string) error {
	if err := os.Remove(filepath.Join(definitions, backupReplacementName(id))); err != nil {
		return err
	}
	return SyncDefinitions(definitions)
}

//go:build linux

package compute

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

const (
	snapshotStatePrefix = "snapshot-state-"
	snapshotStagePrefix = "snapshot-pending-"
	snapshotStateFile   = "state.json"
	snapshotTPMState    = backup.TPMDirectory + "/tpm2-00.permall"
	maxSnapshotState    = 16 << 20
)

type guestFilesystemState struct {
	Definition Definition    `json:"definition"`
	Generation string        `json:"generation"`
	SnapshotID string        `json:"diskSnapshotId"`
	Files      []backup.File `json:"files,omitempty"`
}

func snapshotFirmwareNames(firmware GuestFirmware) []string {
	var names []string
	if firmware.Mode == FirmwareUEFI {
		names = append(names, backup.EFIName)
	}
	if firmware.TPM2 {
		names = append(names, snapshotTPMState)
	}
	return names
}

func (state guestFilesystemState) valid(vm, generation string) bool {
	if state.Definition.ID != vm || state.Definition.Validate() != nil ||
		state.Generation != generation || state.SnapshotID == "" || len(state.SnapshotID) > 128 {
		return false
	}
	names := snapshotFirmwareNames(state.Definition.GuestFirmware)
	if len(state.Files) != len(names) {
		return false
	}
	for i, entry := range state.Files {
		if entry.Name != names[i] || entry.Bytes < 1 || entry.Bytes > maxSnapshotState || !ValidMediaDigest(entry.SHA256) {
			return false
		}
	}
	return true
}

func readGuestFilesystemState(dir, vm, generation string) (guestFilesystemState, error) {
	var state guestFilesystemState
	if !ValidID(vm) || !ValidID(generation) || !trustedImportDir(dir) {
		return state, os.ErrPermission
	}
	path := filepath.Join(dir, snapshotStatePrefix+generation)
	if _, err := os.Lstat(path); err != nil {
		return state, err
	}
	if !trustedImportDir(path) {
		return state, os.ErrPermission
	}
	if err := readPrivateJobRecord(path, snapshotStateFile, &state); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = backup.ErrIntegrity
		}
		return guestFilesystemState{}, err
	}
	if !state.valid(vm, generation) {
		return guestFilesystemState{}, backup.ErrIntegrity
	}
	return state, nil
}

func snapshotFirmwareFile(root *os.Root, name string) (backupSourceFile, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return backupSourceFile{}, fmt.Errorf("open snapshot firmware %s: %v: %w", name, err, ErrVMStateLayout)
	}
	var info unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &info); err != nil {
		f.Close()
		return backupSourceFile{}, err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Mode&0022 != 0 ||
		(name == backup.EFIName && info.Mode&0077 != 0) || info.Size < 1 || info.Size > maxSnapshotState {
		f.Close()
		return backupSourceFile{}, ErrVMStateLayout
	}
	return backupSourceFile{file: f, name: name, info: info}, nil
}

// Keep the opened device files and their revisions across the QMP operation.
// In-place changes and replacements both invalidate the device checkpoint.
func stageGuestFilesystemFirmware(ctx context.Context, vm Definition, sourcePath, stage string,
	capture func() (blockSnapshot, error),
) (blockSnapshot, []backup.File, error) {
	names := snapshotFirmwareNames(vm.GuestFirmware)
	if len(names) == 0 {
		snapshot, err := capture()
		return snapshot, nil, err
	}
	source, err := os.OpenRoot(sourcePath)
	if err != nil {
		return blockSnapshot{}, nil, err
	}
	defer source.Close()
	target, err := os.OpenRoot(stage)
	if err != nil {
		return blockSnapshot{}, nil, err
	}
	defer target.Close()
	if vm.GuestFirmware.TPM2 {
		if err := target.Mkdir(backup.TPMDirectory, 0700); err != nil {
			return blockSnapshot{}, nil, err
		}
	}
	files := make([]backupSourceFile, 0, len(names))
	defer func() {
		for _, file := range files {
			file.file.Close()
		}
	}()
	for _, name := range names {
		file, err := snapshotFirmwareFile(source, name)
		if err != nil {
			return blockSnapshot{}, nil, err
		}
		files = append(files, file)
	}
	entries := make([]backup.File, 0, len(files))
	for _, file := range files {
		if err := copyBackupFile(ctx, target, file.name, file.file, file.info.Size); err != nil {
			return blockSnapshot{}, nil, err
		}
		entry, err := fingerprintSnapshotFirmware(ctx, target, file.name)
		if err != nil {
			return blockSnapshot{}, nil, err
		}
		entries = append(entries, entry)
	}
	snapshot, err := capture()
	if err != nil {
		return blockSnapshot{}, nil, err
	}
	for _, file := range files {
		actual, err := snapshotFirmwareFile(source, file.name)
		if err != nil {
			return blockSnapshot{}, nil, errors.Join(ErrBackupSourceChanged, err)
		}
		actual.file.Close()
		if importDiskRevision(file.info) != importDiskRevision(actual.info) {
			return blockSnapshot{}, nil, ErrBackupSourceChanged
		}
	}
	if vm.GuestFirmware.TPM2 {
		if err := syncBackupTPMDirectory(target); err != nil {
			return blockSnapshot{}, nil, err
		}
	}
	return snapshot, entries, nil
}

func fingerprintSnapshotFirmware(ctx context.Context, root *os.Root, name string) (backup.File, error) {
	file, err := snapshotFirmwareFile(root, name)
	if err != nil {
		return backup.File{}, err
	}
	defer file.file.Close()
	hash := sha256.New()
	n, err := backup.Copy(ctx, hash, file.file)
	if err != nil {
		return backup.File{}, err
	}
	if n != file.info.Size {
		return backup.File{}, ErrBackupSourceChanged
	}
	return backup.File{Name: name, Bytes: n, SHA256: fmt.Sprintf("%x", hash.Sum(nil))}, nil
}

func restoreGuestFilesystemFirmware(ctx context.Context, dir, stage string, state guestFilesystemState) error {
	if len(state.Files) != 0 {
		source, err := os.OpenRoot(filepath.Join(dir, snapshotStatePrefix+state.Generation))
		if err != nil {
			return err
		}
		defer source.Close()
		target, err := os.OpenRoot(stage)
		if err != nil {
			return err
		}
		defer target.Close()
		if state.Definition.GuestFirmware.TPM2 {
			if err := target.Mkdir(backup.TPMDirectory, 0700); err != nil {
				return err
			}
		}
		for _, entry := range state.Files {
			file, err := snapshotFirmwareFile(source, entry.Name)
			if err != nil {
				return errors.Join(backup.ErrIntegrity, err)
			}
			if file.info.Size != entry.Bytes {
				file.file.Close()
				return backup.ErrIntegrity
			}
			// Verify the copy, so validation also covers concurrent writes to the source.
			err = copyBackupFile(ctx, target, entry.Name, file.file, entry.Bytes)
			file.file.Close()
			if err != nil {
				return err
			}
			actual, err := fingerprintSnapshotFirmware(ctx, target, entry.Name)
			if err != nil {
				return err
			}
			if entry != actual {
				return backup.ErrIntegrity
			}
		}
		if state.Definition.GuestFirmware.TPM2 {
			if err := syncBackupTPMDirectory(target); err != nil {
				return err
			}
		}
	}
	return prepareGuestFirmware(stage, state.Definition.GuestFirmware)
}

//go:build linux

package compute

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
	"virtualization-platform/storage-engine"
)

const recoveryStateDirectoryPrefix = "bbhyper-guest-"

func ReadRecoveryDisks(ctx context.Context) (RecoveryDiskInventory, error) {
	result := RecoveryDiskInventory{Disks: []RecoveryDisk{}}
	err := WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		volumes, zfsState := storage.ObserveVMRecoveryVolumes(ctx)
		result.ZFSState = zfsState
		disks, err := collectRecoveryDisks(ctx, DefinitionsDir, "/var/lib", "/run", volumes)
		if err == nil {
			result.Disks = disks
		}
		return err
	})
	return result, err
}

func collectRecoveryDisks(ctx context.Context, definitions, stateRoot, runtimeRoot string, volumes []storage.RecoveryVMVolume) ([]RecoveryDisk, error) {
	root, err := os.OpenRoot(stateRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	ids, err := managedRecoveryStateIDs(root)
	if err != nil {
		return nil, err
	}
	zfsDisks := make(map[string][]storage.RecoveryVMVolume)
	for _, volume := range volumes {
		ids[volume.VMID] = true
		zfsDisks[volume.VMID] = append(zfsDisks[volume.VMID], volume)
	}
	disks := []RecoveryDisk{}
	for id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		inUse, err := recoveryGuestInUse(definitions, runtimeRoot, id)
		if err != nil {
			return nil, err
		}
		if inUse {
			continue
		}
		retired, err := DefinitionRetired(definitions, id)
		if err != nil {
			return nil, err
		}
		directory, err := storage.ManagedVMStateDirectory(root, stateRoot, id)
		if err != nil && !errors.Is(err, ErrVMStateLayout) {
			return nil, err
		}
		if directory != "" {
			local, err := readRecoveryQCOW2Files(ctx, root, directory, id, retired)
			if err != nil {
				return nil, err
			}
			disks = append(disks, local...)
		}
		for _, volume := range zfsDisks[id] {
			disks = append(disks, RecoveryDisk{VMID: id, Name: volume.Dataset, Format: "zvol",
				SizeBytes: volume.SizeBytes, Revision: recoveryVolumeRevision(volume), Review: volume.MigrationRecord,
				Retired: retired, ZFSVolume: volume.Ref, ZFSReadOnly: volume.ReadOnly})
		}
	}
	slices.SortFunc(disks, func(a, b RecoveryDisk) int {
		if order := strings.Compare(a.VMID, b.VMID); order != 0 {
			return order
		}
		if order := strings.Compare(a.Format, b.Format); order != 0 {
			return order
		}
		return strings.Compare(a.Name, b.Name)
	})
	return disks, nil
}

func managedRecoveryStateIDs(root *os.Root) (map[string]bool, error) {
	ids := make(map[string]bool)
	for _, directory := range []string{".", "private"} {
		info, err := root.Lstat(directory)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, ErrVMStateLayout
		}
		dir, err := root.Open(directory)
		if err != nil {
			return nil, err
		}
		entries, err := dir.ReadDir(-1)
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			id, matched := strings.CutPrefix(entry.Name(), recoveryStateDirectoryPrefix)
			if matched && ValidID(id) {
				ids[id] = true
			}
		}
	}
	return ids, nil
}

func recoveryGuestInUse(definitions, runtime string, id string) (bool, error) {
	for _, path := range []string{
		filepath.Join(definitions, id+".json"), filepath.Join(runtime, recoveryStateDirectoryPrefix+id),
	} {
		_, err := os.Lstat(path)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

func readRecoveryQCOW2Files(ctx context.Context, state *os.Root, directory, vmID string, retired bool) ([]RecoveryDisk, error) {
	root, err := state.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	var disks []RecoveryDisk
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := entry.Name()
		diskID, dataDisk := recoveryDataDiskID(name)
		if (name != "disk.qcow2" && !dataDisk) || entry.Type()&os.ModeType != 0 {
			continue
		}
		file, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ELOOP) {
			continue
		}
		if err != nil {
			return nil, err
		}
		size, review := inspectRecoveryQCOW2(file, diskID)
		var info unix.Stat_t
		statErr := unix.Fstat(int(file.Fd()), &info)
		if err := file.Close(); err != nil {
			return nil, err
		}
		if statErr != nil {
			return nil, statErr
		}
		disks = append(disks, RecoveryDisk{VMID: vmID, DiskID: diskID, Name: name, Format: "qcow2",
			SizeBytes: size, Revision: importDiskRevision(info), Review: review, Retired: retired})
	}
	return disks, nil
}

func recoveryVolumeRevision(volume storage.RecoveryVMVolume) string {
	stamp := fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%t\x00%t",
		volume.Ref.PoolGUID, volume.Ref.VolumeGUID, volume.Dataset, volume.SizeBytes,
		volume.ReadOnly, volume.MigrationRecord)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(stamp)))
}

func recoveryDataDiskID(name string) (string, bool) {
	id, ok := strings.CutPrefix(strings.TrimSuffix(name, ".qcow2"), "data-")
	if !ok || !ValidID(id) || backup.DataDiskName(id) != name {
		return "", false
	}
	return id, true
}

func inspectRecoveryQCOW2(file *os.File, diskID string) (uint64, bool) {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return 0, true
	}
	var header [104]byte
	n, _ := file.ReadAt(header[:], 0)
	if n < 72 || string(header[:4]) != "QFI\xfb" {
		return 0, true
	}
	version := binary.BigEndian.Uint32(header[4:8])
	size := binary.BigEndian.Uint64(header[24:32])
	clusterBits := binary.BigEndian.Uint32(header[20:24])
	review := size == 0 || clusterBits < 9 || clusterBits > 21 ||
		binary.BigEndian.Uint64(header[8:16]) != 0 || binary.BigEndian.Uint32(header[16:20]) != 0 ||
		binary.BigEndian.Uint32(header[32:36]) != 0
	switch version {
	case 2:
	case 3:
		review = review || n < len(header) || binary.BigEndian.Uint64(header[72:80]) != 0
	default:
		return 0, true
	}
	if diskID != "" {
		var identity [36]byte
		n, err := unix.Fgetxattr(int(file.Fd()), dataDiskIdentityAttribute, identity[:])
		review = review || err != nil || n != len(identity) || string(identity[:]) != diskID
	}
	return size, review
}

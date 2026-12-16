package compute

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
)

var (
	errLiveReplicaLayout       = errors.New("live replication requires a BIOS VM with standalone QCOW2 disks, all attached")
	errLiveReplicaNeedsRunning = errors.New("live replication requires a running VM")
)

type liveReplicaDisk struct {
	sourceDevice uint64
	id           string
	slot         int
	bytes        uint64
	source       string
	identity     string
	base         string
	scratch      openDiskImport
}

func captureLiveLocalQCOW2(ctx context.Context, repository *backup.Repository, stage *backup.Stage,
	device uint64, vmID, operationID, expected string,
) (backup.RecoveryPoint, error) {
	namespace, err := repository.CheckpointNamespace()
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	lock := filepath.Join(DefinitionsDir, ".local-replica-locks", "live-"+vmID)
	if err := os.Mkdir(lock, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return backup.RecoveryPoint{}, err
	}
	if !trustedImportDir(lock) {
		return backup.RecoveryPoint{}, ErrBackupJobConflict
	}
	var point backup.RecoveryPoint
	err = WithDefinitionLock(ctx, lock, true, func() error {
		var err error
		point, err = backupLiveLocalQCOW2(ctx, repository, stage, device, vmID, operationID, expected, "bbh-live-cbt-"+namespace+"-")
		return err
	})
	return point, err
}

func backupLiveLocalQCOW2(ctx context.Context, repository *backup.Repository, stage *backup.Stage, device uint64,
	vmID, operationID, expected, prefix string,
) (backup.RecoveryPoint, error) {
	var vm Definition
	var disks []liveReplicaDisk
	var captured time.Time
	var scratch *os.File
	defer func() {
		if scratch != nil {
			scratch.Close()
		}
	}()
	capture := liveReplicaCapture{socket: SocketPath(vmID), operation: operationID}
	base := latestVMBackupPoint(repository, vmID)
	if base != nil {
		defer base.Close()
	}
	defer func() {
		for _, disk := range disks {
			if disk.scratch.file != nil {
				disk.scratch.file.Close()
			}
		}
	}()
	bitmap := prefix + operationID
	err := WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		var err error
		vm, err = Load(DefinitionsDir, vmID)
		if err != nil {
			return err
		}
		if expected != "" && vm.Revision() != expected {
			return ErrBackupSourceChanged
		}
		if !vm.LiveQCOW2ReplicaConfigured() {
			return errLiveReplicaLayout
		}
		if err := CheckVMOwnership(ctx, vm); err != nil {
			return err
		}
		if err := EnsureVMStorageMoveIdle(DefinitionsDir, vmID); err != nil {
			return err
		}
		state, err := PowerState(ctx, vmID)
		if err != nil {
			return err
		}
		if state != "running" {
			return errLiveReplicaNeedsRunning
		}
		layout, err := InspectVMState("/var/lib", vmID)
		if err != nil {
			return err
		}
		capture.identity, err = guestFilesystemSocketIdentity(capture.socket)
		if errors.Is(err, os.ErrNotExist) {
			return errLiveReplicaNeedsRunning
		}
		if err != nil {
			return err
		}
		if err := capture.reap(ctx); err != nil {
			return err
		}
		disks, err = capture.sourceDisks(ctx, vm, layout, device, base, prefix)
		if err != nil {
			return err
		}
		// Only a scheduled live backup carries a pinned VM revision.
		if expected != "" {
			scratch, err = liveBackupScratch(ctx, vmID, device, disks)
			if err != nil {
				return err
			}
		}
		if scratch == nil {
			scratch, err = stage.Root().Open(".")
			if err != nil {
				return err
			}
		}
		for i := range disks {
			disks[i].scratch, err = createLiveReplicaScratch(ctx, scratch, disks[i].bytes)
			if err != nil {
				return err
			}
		}
		capture.started = true
		// Record a conservative timestamp just before the group transaction
		// captures the guest-visible content of all disks.
		captured = time.Now().UTC()
		return capture.start(ctx, disks, bitmap)
	})
	if !capture.started {
		return backup.RecoveryPoint{}, err
	}
	if err == nil {
		err = capture.wait(ctx, disks)
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
	cleanupErr := capture.reap(cleanup)
	cancel()
	if err := errors.Join(err, cleanupErr); err != nil {
		return backup.RecoveryPoint{}, err
	}
	manifest, err := writeLiveReplicaManifest(ctx, stage, vm, disks, base, operationID, captured)
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	var point backup.RecoveryPoint
	err = WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		current, err := Load(DefinitionsDir, vmID)
		if err != nil {
			return err
		}
		if current.Revision() != vm.Revision() {
			return ErrBackupSourceChanged
		}
		if err := CheckVMOwnership(ctx, current); err != nil {
			return err
		}
		point, err = stage.Seal(manifest)
		if err != nil {
			return err
		}
		return stage.Publish()
	})
	if err == nil {
		capture.retire(ctx, disks, prefix, bitmap)
	}
	return point, err
}

const scratchConfigDir = DefinitionsDir + "/.backup-scratch"

type scratchConfig struct {
	StorageID string `json:"storageId"`
}

func liveBackupScratch(ctx context.Context, vmID string, destination uint64, disks []liveReplicaDisk) (*os.File, error) {
	if !ValidID(vmID) {
		return nil, ErrBackupJobConflict
	}
	if _, err := os.Lstat(scratchConfigDir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if !trustedImportDir(scratchConfigDir) {
		return nil, ErrBackupJobConflict
	}
	var cfg scratchConfig
	if err := readPrivateJobRecord(scratchConfigDir, vmID+".json", &cfg); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil || cfg.StorageID == "" {
		return nil, ErrBackupJobConflict
	}
	dir, err := backup.OpenBackupScratch(ctx, cfg.StorageID)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			dir.Close()
		}
	}()
	if err = reserveScratch(dir, destination, disks); err != nil {
		return nil, err
	}
	ok = true
	return dir, nil
}
func reserveScratch(dir *os.File, destination uint64, disks []liveReplicaDisk) error {
	var err error
	var stat unix.Stat_t
	if err = unix.Fstat(int(dir.Fd()), &stat); err != nil {
		return err
	}
	if uint64(stat.Dev) == destination {
		return ErrReplicaSourceFilesystem
	}
	var required uint64
	for _, disk := range disks {
		if disk.sourceDevice == uint64(stat.Dev) {
			return ErrReplicaSourceFilesystem
		}
		// Reserve headroom for QCOW metadata; do not rely on sparse-file size.
		if disk.bytes > (1<<62) || required > (1<<63)-disk.bytes-disk.bytes/32-(16<<20) {
			return ErrDiskCapacity
		}
		required += disk.bytes + disk.bytes/32 + (16 << 20)
	}
	if err = unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	if err = checkDiskCapacity("/proc/self/fd/"+strconv.Itoa(int(dir.Fd())), required); err != nil {
		return err
	}
	return nil
}

func createLiveReplicaScratch(ctx context.Context, dir *os.File, size uint64) (openDiskImport, error) {
	path := "/proc/self/fd/" + strconv.FormatUint(uint64(dir.Fd()), 10)
	virtual := strconv.FormatUint(size, 10)
	required, err := requiredDiskBytes(ctx, virtual)
	if err != nil {
		return openDiskImport{}, err
	}
	if err := checkDiskCapacity(path, required); err != nil {
		return openDiskImport{}, err
	}
	fd, err := unix.Openat(int(dir.Fd()), ".", unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
	if err != nil {
		return openDiskImport{}, err
	}
	file := os.NewFile(uintptr(fd), "QCOW2 replica scratch disk")
	if err := createEmptyQCOW2On(ctx, "/proc/self/fd/3", path, virtual, required, file); err != nil {
		file.Close()
		return openDiskImport{}, err
	}
	return backupTrackingDisk(file, nil)
}

func writeLiveReplicaManifest(ctx context.Context, stage *backup.Stage, vm Definition, disks []liveReplicaDisk,
	base *backup.Point, operationID string, captured time.Time,
) (backup.Manifest, error) {
	definition, err := json.Marshal(vm)
	if err != nil {
		return backup.Manifest{}, err
	}
	manifest := backup.Manifest{Version: backup.ChunkedVersion, VMID: vm.ID, ID: operationID, LiveReplica: true,
		CreatedAt: captured, Definition: definition, VirtualBytes: vm.SystemDiskBytes()}
	if len(disks) > 1 {
		manifest.Version = backup.MultiDiskVersion
		manifest.ChunkedDataDisks = make(map[string]backup.ChunkedDataDisk, len(disks)-1)
	}
	for _, disk := range disks {
		entry, metadata, err := disk.write(ctx, stage, vm.ID, base)
		if err != nil {
			return backup.Manifest{}, err
		}
		manifest.Files = append(manifest.Files, entry)
		if disk.id == "" {
			manifest.ChunkedDisk = &metadata
		} else {
			manifest.ChunkedDataDisks[disk.id] = backup.ChunkedDataDisk{VirtualBytes: disk.bytes, ChunkedDisk: metadata}
		}
	}
	return manifest, nil
}

func (disk liveReplicaDisk) write(ctx context.Context, stage *backup.Stage, vmID string, base *backup.Point) (backup.File, backup.ChunkedDisk, error) {
	bitmap := ""
	info := backup.ChunkedDisk{SourceIdentity: disk.identity, Mode: backup.FullDiskBackup}
	if disk.base == "" {
		base = nil
	} else {
		bitmap = liveReplicaTransferBitmap
		info.Mode, info.BasePointID = backup.IncrementalDiskBackup, base.Manifest.ID
	}
	view, err := openBackupDiskView(ctx, disk.scratch, bitmap)
	if err != nil {
		return backup.File{}, info, err
	}
	defer view.Close()
	reader, changed, err := backupViewReader(ctx, view, disk.bytes, bitmap)
	if err != nil {
		return backup.File{}, info, err
	}
	defer reader.Close()
	for _, block := range changed {
		if block.Offset%backup.DiskChunkBytes != 0 ||
			(block.Length%backup.DiskChunkBytes != 0 && block.Offset+block.Length != disk.bytes) {
			return backup.File{}, info, backup.ErrIntegrity
		}
	}
	if disk.id == "" {
		entry, err := stage.WriteChunkedDisk(ctx, vmID, disk.bytes, reader, base, changed)
		info.StoredBytes = stage.ChunkedDiskStoredBytes()
		return entry, info, err
	}
	entry, written, err := stage.WriteChunkedDataDisk(ctx, vmID, disk.id, disk.bytes, reader, base, changed)
	info.StoredBytes = written
	return entry, info, err
}

// BackupScratch selects the mount for the next scheduled live capture.
// A running capture keeps its pinned descriptor regardless of later edits.
func BackupScratch(ctx context.Context, args []string) (string, error) {
	if os.Geteuid() != 0 || len(args) < 2 || !ValidID(args[1]) {
		return "", ErrBackupJobConflict
	}
	vm := args[1]
	name := vm + ".json"
	var selected string
	err := WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		d, err := Load(DefinitionsDir, vm)
		if err != nil {
			return err
		}
		if err = CheckVMOwnership(ctx, d); err != nil {
			return err
		}
		if err = os.Mkdir(scratchConfigDir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if !trustedImportDir(scratchConfigDir) {
			return ErrBackupJobConflict
		}
		if err = SyncDefinitions(DefinitionsDir); err != nil {
			return err
		}
		switch {
		case args[0] == "status" && len(args) == 2:
			var cfg scratchConfig
			if e := readPrivateJobRecord(scratchConfigDir, name, &cfg); e != nil && !errors.Is(e, os.ErrNotExist) {
				return e
			}
			selected = cfg.StorageID
		case args[0] == "clear" && len(args) == 2:
			if e := os.Remove(filepath.Join(scratchConfigDir, name)); e != nil && !errors.Is(e, os.ErrNotExist) {
				return e
			}
			return SyncDefinitions(scratchConfigDir)
		case args[0] == "set" && len(args) == 3:
			selected = args[2]
			if selected == "" || d.SystemDiskStorageID == selected || d.ZFSVolume.Valid() || d.LinkedTemplate != "" || d.GuestFirmware.NeedsHostSupport() {
				return errLiveReplicaLayout
			}
			disks := []liveReplicaDisk{{bytes: d.SystemDiskBytes()}}
			for _, disk := range d.DataDisks {
				if disk.ID == "" {
					continue
				}
				if disk.Disconnected || disk.StorageID == selected {
					return errLiveReplicaLayout
				}
				disks = append(disks, liveReplicaDisk{bytes: disk.SizeGiB << 30})
			}
			dir, e := backup.OpenBackupScratch(ctx, selected)
			if e != nil {
				return e
			}
			defer dir.Close()
			if e = reserveScratch(dir, 0, disks); e != nil {
				return e
			}
			fd, e := unix.Openat(int(dir.Fd()), ".", unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
			if e != nil {
				return e
			}
			if e = unix.Close(fd); e != nil {
				return e
			}
			return savePrivateJobRecord(scratchConfigDir, name, scratchConfig{StorageID: selected}, true)
		default:
			return ErrBackupJobConflict
		}
		return nil
	})
	return selected, err
}

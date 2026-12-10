package compute

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

var errBackupInstallationInProgress = errors.New("complete the VM installation before making a cold backup")

type backupSourceFile struct {
	file *os.File
	name string
	info unix.Stat_t
}

type backupSource struct {
	vm       Definition
	disk     openDiskImport
	ownsDisk bool
	files    []backupSourceFile
}

func (s *backupSource) close() {
	if s.ownsDisk {
		s.disk.file.Close()
	}
	for _, file := range s.files {
		file.file.Close()
	}
}

func (s *backupSource) matches(current *backupSource) bool {
	return importDiskRevision(s.disk.info) == importDiskRevision(current.disk.info) && s.matchesVMState(current)
}

func (s *backupSource) matchesVMState(current *backupSource) bool {
	if s.vm.Revision() != current.vm.Revision() || len(s.files) != len(current.files) {
		return false
	}
	for i, file := range s.files {
		actual := current.files[i]
		if file.name != actual.name || importDiskRevision(file.info) != importDiskRevision(actual.info) {
			return false
		}
	}
	return true
}

func BackupLocalVM(ctx context.Context, repository *backup.Repository, vmID, id string) (backup.RecoveryPoint, error) {
	return backupLocalVM(ctx, repository, vmID, id, DefinitionsDir, "/var/lib")
}

func backupLocalVM(ctx context.Context, repository *backup.Repository, vmID, id, definitions, state string) (backup.RecoveryPoint, error) {
	return backupLocalVMWithPolicy(ctx, repository, vmID, id, definitions, state, "", false)
}

func backupLocalVMRevision(ctx context.Context, repository *backup.Repository, vmID, id, definitions, state, expected string) (backup.RecoveryPoint, error) {
	return backupLocalVMWithPolicy(ctx, repository, vmID, id, definitions, state, expected, true)
}

func backupLocalVMWithPolicy(ctx context.Context, repository *backup.Repository, vmID, id, definitions, state, expected string, allowChunked bool) (backup.RecoveryPoint, error) {
	if !ValidID(vmID) || !backup.ValidID(id) {
		return backup.RecoveryPoint{}, backup.ErrRepository
	}
	stage, err := repository.BeginWithContext(ctx, id)
	if errors.Is(err, os.ErrExist) {
		point, err := repository.OpenPoint(id)
		if err != nil {
			return backup.RecoveryPoint{}, err
		}
		defer point.Close()
		if point.Manifest.VMID != vmID {
			return backup.RecoveryPoint{}, os.ErrExist
		}
		if expected != "" {
			var saved Definition
			if err := json.Unmarshal(point.Manifest.Definition, &saved); err != nil || saved.Revision() != expected {
				return backup.RecoveryPoint{}, os.ErrExist
			}
		}
		return point.RecoveryPoint, point.Verify(ctx)
	}
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	defer stage.Close()
	if allowChunked && backupCBTAvailable() {
		point, err := backupChunkedVM(ctx, repository, stage, vmID, id, definitions, state, expected, nil)
		if !errors.Is(err, errBackupChunkedUnavailable) {
			return point, err
		}
	}
	var source *backupSource
	if err := WithDefinitionLock(ctx, definitions, false, func() error {
		var err error
		source, err = captureBackupSource(ctx, definitions, state, vmID, nil)
		return err
	}); err != nil {
		return backup.RecoveryPoint{}, err
	}
	defer source.close()
	if expected != "" && expected != source.vm.Revision() {
		return backup.RecoveryPoint{}, ErrBackupSourceChanged
	}

	conversionSource := source.disk
	if !source.vm.ZFSVolume.Valid() {
		// After the guest has started, systemd may own the protected QCOW2
		// under a dynamic UID. Bubblewrap drops the capabilities for reopening
		// that source, so use the same file-owner credential as chunked backup.
		conversionSource.sandbox.credential = diskOwnerCredential(conversionSource)
	}
	converted, err := convertOpenDisk(ctx, conversionSource, source.vm.SystemDiskBytes(), stage.DiskPath())
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	diskEntry, err := stage.Fingerprint(ctx, backup.DiskName)
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	files, err := copyBackupState(ctx, stage, source, diskEntry, nil)
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	metadata, err := json.Marshal(source.vm)
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	point, err := stage.Seal(backup.Manifest{
		Version: backup.Version, ID: id, VMID: vmID, CreatedAt: time.Now().UTC(),
		Definition: metadata, VirtualBytes: converted.VirtualBytes, Files: files,
	})
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	err = WithDefinitionLock(ctx, definitions, true, func() error {
		current, err := captureBackupSource(ctx, definitions, state, vmID, source)
		if err != nil {
			return err
		}
		defer current.close()
		if !source.matches(current) {
			return ErrBackupSourceChanged
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return stage.Publish()
	})
	if err != nil {
		return backup.RecoveryPoint{}, err
	}
	return point, nil
}

func copyBackupState(ctx context.Context, stage *backup.Stage, source *backupSource, diskEntry backup.File, indexedData map[string]backup.File) ([]backup.File, error) {
	if source.vm.GuestFirmware.TPM2 {
		if err := stage.Root().Mkdir(backup.TPMDirectory, 0700); err != nil {
			return nil, err
		}
	}
	files := []backup.File{diskEntry}
	for _, file := range source.files {
		if index, saved := indexedData[file.name]; saved {
			files = append(files, index)
			continue
		}
		if err := copyBackupFile(ctx, stage.Root(), file.name, file.file, file.info.Size); err != nil {
			return nil, err
		}
		entry, err := stage.Fingerprint(ctx, file.name)
		if err != nil {
			return nil, err
		}
		files = append(files, entry)
	}
	if source.vm.GuestFirmware.TPM2 {
		if err := syncBackupTPMDirectory(stage.Root()); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func captureBackupSource(ctx context.Context, definitions, state, vmID string, previous *backupSource) (*backupSource, error) {
	if err := EnsureVMStorageMoveIdle(definitions, vmID); err != nil {
		return nil, err
	}
	vm, err := Load(definitions, vmID)
	if err != nil {
		return nil, err
	}
	if previous != nil && previous.vm.Revision() != vm.Revision() {
		return nil, ErrBackupSourceChanged
	}
	power, err := PowerState(ctx, vmID)
	if err != nil {
		return nil, err
	}
	if power != "stopped" {
		return nil, ErrPowerState
	}
	if vm.UbuntuAutoinstall {
		return nil, errBackupInstallationInProgress
	}
	layout, err := InspectVMState(state, vmID)
	if err != nil {
		return nil, err
	}
	return openStoppedVMSource(ctx, vm, layout, previous)
}

// The caller checks power and holds the definition lock.
func openStoppedVMSource(ctx context.Context, vm Definition, layout ManagedVMState, previous *backupSource) (_ *backupSource, err error) {
	snapshot := &backupSource{vm: vm}
	defer func() {
		if err != nil {
			snapshot.close()
		}
	}()
	if previous != nil && vm.ZFSVolume.Valid() {
		if layout.Disk || verifyColdZFSSystemDisk(ctx, vm, previous.disk.file) != nil {
			return nil, ErrBackupSourceChanged
		}
		snapshot.disk = previous.disk
		if err := unix.Fstat(int(snapshot.disk.file.Fd()), &snapshot.disk.info); err != nil {
			return nil, err
		}
	} else {
		snapshot.disk, err = openColdSystemDisk(ctx, vm, layout)
		if err != nil {
			return nil, err
		}
		snapshot.ownsDisk = true
	}
	for _, disk := range vm.DataDisks {
		if disk == (VMDataDisk{}) {
			continue
		}
		var file *os.File
		if disk.StorageID == "" {
			if !layout.Directory {
				return nil, ErrVMStateLayout
			}
			file, err = openVMDataDiskWithAccess(layout.directoryPath, disk, os.O_RDONLY)
		} else {
			file, err = openMountedVMDataDisk(ctx, vm.ID, disk, os.O_RDONLY)
		}
		if err != nil {
			return nil, err
		}
		var info unix.Stat_t
		if err := unix.Fstat(int(file.Fd()), &info); err != nil {
			file.Close()
			return nil, err
		}
		snapshot.files = append(snapshot.files, backupSourceFile{file: file, name: disk.fileName(), info: info})
	}
	if vm.GuestFirmware.Mode != FirmwareUEFI && !vm.GuestFirmware.TPM2 {
		return snapshot, nil
	}
	if !layout.Directory {
		return nil, ErrVMStateLayout
	}
	root, err := os.OpenRoot(layout.directoryPath)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var names []string
	if vm.GuestFirmware.Mode == FirmwareUEFI {
		names = append(names, backup.EFIName)
	}
	if vm.GuestFirmware.TPM2 {
		tpmFiles, err := listBackupTPMFiles(root)
		if err != nil {
			return nil, err
		}
		names = append(names, tpmFiles...)
	}
	for _, name := range names {
		file, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			return nil, err
		}
		var info unix.Stat_t
		if err := unix.Fstat(int(file.Fd()), &info); err != nil {
			file.Close()
			return nil, err
		}
		// swtpm can create group-readable files inside its private state directory.
		if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Mode&0022 != 0 || info.Size > 16<<20 {
			file.Close()
			return nil, fmt.Errorf("%w: invalid backup source %s (mode %o, size %d)", ErrVMStateLayout, name, info.Mode, info.Size)
		}
		if name == backup.EFIName && (info.Mode&0077 != 0 || info.Size == 0) {
			file.Close()
			return nil, fmt.Errorf("%w: invalid EFI state", ErrVMStateLayout)
		}
		snapshot.files = append(snapshot.files, backupSourceFile{file: file, name: name, info: info})
	}
	return snapshot, nil
}

func listBackupTPMFiles(root *os.Root) ([]string, error) {
	entry, err := root.Lstat(backup.TPMDirectory)
	if err != nil {
		return nil, err
	}
	if !entry.IsDir() || entry.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("%w: invalid TPM state directory", ErrVMStateLayout)
	}
	dir, err := root.OpenFile(backup.TPMDirectory, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	if len(entries) > 32 {
		return nil, fmt.Errorf("%w: too many TPM state files", ErrVMStateLayout)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !backup.ValidStateName(entry.Name()) {
			return nil, fmt.Errorf("%w: unexpected TPM state file %q", ErrVMStateLayout, entry.Name())
		}
		names = append(names, backup.TPMDirectory+"/"+entry.Name())
	}
	slices.Sort(names)
	return names, nil
}

func copyBackupFile(ctx context.Context, target *os.Root, name string, source *os.File, size int64) error {
	file, err := target.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	count, err := backup.Copy(ctx, file, io.NewSectionReader(source, 0, size))
	if err != nil {
		return err
	}
	if count != size {
		return io.ErrUnexpectedEOF
	}
	return file.Sync()
}

func syncBackupTPMDirectory(root *os.Root) error {
	dir, err := root.Open(backup.TPMDirectory)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func diskConverterInput(file *os.File, info unix.Stat_t) openDiskImport {
	return openDiskImport{file: file, info: info, format: "qcow2", driver: "qcow2", argument: importSource, extent: importSource, size: info.Size}
}

type BackupRestoreOptions struct {
	VMID               string
	Name               string
	NetworkVLAN        uint16
	NetworkGeneration  string
	AdditionalNetworks network.VMNetworkMappings
	ZFSPoolGUID        string
	ReplaceRevision    string
	ConfirmName        string `json:",omitempty"`
	DataStorageID      string `json:",omitempty"`
}

var errRestoreNetworkMissing = errors.New("the selected restore network no longer exists")
var errRestoreNoDataDisks = errors.New("the selected recovery point contains no data disks")

func RestoreLocalVMBackup(ctx context.Context, point *backup.Point, options BackupRestoreOptions) (Definition, error) {
	if options.DataStorageID != "" && !mountedVMDataReady() {
		return Definition{}, backup.ErrLocalBackupStorage
	}
	if options.ZFSPoolGUID != "" && !ZFSSystemDiskReady() {
		return Definition{}, storage.ErrZFSUnavailable
	}
	return restoreLocalVMBackup(ctx, point, options, DefinitionsDir, "/var/lib", network.GroupsDir)
}

// RestoreLocalBackupDisk writes the verified system disk as a standalone QCOW2.
// The destination must be a new file and the backup is opened read-only.
func RestoreLocalBackupDisk(ctx context.Context, point *backup.Point, target string) (DiskConversion, error) {
	return RestoreBackupDisk(ctx, point, "", target)
}

// RestoreBackupDisk writes one verified disk as a standalone QCOW2. An empty
// disk ID selects the system disk. The destination must be new.
func RestoreBackupDisk(ctx context.Context, point *backup.Point, diskID, target string) (DiskConversion, error) {
	if !filepath.IsAbs(target) || filepath.Ext(target) != ".qcow2" {
		return DiskConversion{}, errors.New("use an absolute .qcow2 destination path")
	}
	entry, capacity, err := point.Manifest.DiskFile(diskID)
	if err != nil {
		return DiskConversion{}, err
	}
	return restoreBackupDisk(ctx, point, entry, capacity, backupDiskOutput{path: target})
}

type backupDiskOutput struct {
	path    string
	prepare func(*os.File) error
	confirm func() error
}

func restoreBackupDisk(ctx context.Context, point *backup.Point, entry backup.File, capacity uint64, output backupDiskOutput) (DiskConversion, error) {
	if _, indexed := point.Manifest.IndexedDiskCapacity(entry.Name); indexed {
		root, name, err := openDiskConversionTarget(output.path)
		if err != nil {
			return DiskConversion{}, err
		}
		defer root.Close()
		return restoreIndexedBackupDisk(ctx, point, entry, capacity, root, name, output)
	}
	file, err := point.OpenVerified(ctx, entry)
	if err != nil {
		return DiskConversion{}, err
	}
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &info); err != nil {
		return DiskConversion{}, err
	}
	source := diskConverterInput(file, info)
	source.checkBeforePublish = func() error {
		if err := backup.CheckFile(ctx, file, entry); err != nil {
			return err
		}
		if output.confirm != nil {
			return output.confirm()
		}
		return nil
	}
	source.prepareOutput = output.prepare
	return convertOpenDisk(ctx, source, capacity, output.path)
}

func restoreIndexedBackupDisk(ctx context.Context, point *backup.Point, entry backup.File, capacity uint64,
	root *os.Root, name string, output backupDiskOutput) (DiskConversion, error) {
	directory, err := root.Open(".")
	if err != nil {
		return DiskConversion{}, err
	}
	defer directory.Close()
	file, err := point.MaterializeDiskIndex(ctx, entry.Name, fmt.Sprintf("/proc/self/fd/%d", directory.Fd()))
	if err != nil {
		return DiskConversion{}, err
	}
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &info); err != nil {
		return DiskConversion{}, err
	}
	source := diskConverterInput(file, info)
	source.format, source.driver, source.managedSnapshots = "raw", "raw", false
	source.prepareOutput = output.prepare
	source.checkBeforePublish = output.confirm
	return convertOpenDiskAt(ctx, source, capacity, root, name)
}

func restoreIndexedDataDisk(ctx context.Context, point *backup.Point, entry backup.File, disk VMDataDisk, root *os.Root) error {
	_, err := restoreIndexedBackupDisk(ctx, point, entry, disk.SizeGiB<<30, root, disk.fileName(), backupDiskOutput{
		prepare: func(file *os.File) error {
			return unix.Fsetxattr(int(file.Fd()), dataDiskIdentityAttribute, []byte(disk.ID), unix.XATTR_CREATE)
		},
	})
	return err
}

func restoreLocalVMBackup(ctx context.Context, point *backup.Point, options BackupRestoreOptions, definitions, state, groups string) (Definition, error) {
	if options.ReplaceRevision != "" && (!ValidMediaDigest(options.ReplaceRevision) || options.ZFSPoolGUID != "" || options.Name != "" || options.DataStorageID != "") {
		return Definition{}, errors.New("replacement requires an approved local VM revision and retains the target name")
	}
	vm, err := backupRestoreDefinition(point, options, groups)
	if err != nil {
		return Definition{}, err
	}
	checkNetwork := func() error {
		err := vm.CheckNetworkGroups(groups)
		if errors.Is(err, os.ErrNotExist) {
			return errRestoreNetworkMissing
		}
		return err
	}
	if options.ReplaceRevision != "" {
		request, err := backupReplacementIdentity(options, point.SHA256)
		if err != nil {
			return Definition{}, err
		}
		return replaceVMFromBackup(ctx, vm, request, options.ReplaceRevision, options.ConfirmName,
			definitions, state, groups, PowerState, func(stage string, target Definition, mounted mountedDataTargets) (DiskConversion, error) {
				if err := checkNetwork(); err != nil {
					return DiskConversion{}, err
				}
				return restoreBackupFiles(ctx, point, target, stage, true, mounted)
			})
	}
	request, err := json.Marshal(struct {
		VM     Definition
		Backup string
		Pool   string `json:",omitempty"`
	}{vm, point.SHA256, options.ZFSPoolGUID})
	if err != nil {
		return Definition{}, err
	}
	identity := fmt.Sprintf("%x", sha256.Sum256(request))
	pool := options.ZFSPoolGUID
	if pool != "" && point.Manifest.VirtualBytes%(1<<30) != 0 {
		return Definition{}, errRestoreVolumeSize
	}
	systemDisk, _, err := point.Manifest.DiskFile("")
	if err != nil {
		return Definition{}, err
	}
	direct := pool != "" && systemDisk.Name == backup.DiskIndexName
	return provisionVMState(ctx, vm, identity, definitions, state, groups, pool, func(stage string) (Definition, error) {
		return stageVMState(stage, func() (Definition, error) {
			if err := checkNetwork(); err != nil {
				return Definition{}, err
			}
			return stageBackupRestore(ctx, point, vm, identity, stage, pool, direct)
		})
	})
}

func stageBackupRestore(ctx context.Context, point *backup.Point, vm Definition, identity, stage, pool string, direct bool) (_ Definition, err error) {
	mounted, err := prepareMountedDataTargets(ctx, vm, identity)
	if err != nil {
		return Definition{}, err
	}
	defer func() { err = errors.Join(err, mounted.close()) }()
	system, err := restoreBackupFiles(ctx, point, vm, stage, !direct, mounted)
	if err != nil {
		return Definition{}, err
	}
	var candidate Definition
	if pool == "" {
		candidate, err = recordImportedDisk(vm, identity, stage, system)
	} else {
		candidate, err = stageRestoredVMVolume(ctx, point, vm, identity, stage, pool, direct)
	}
	if err != nil || mounted == nil {
		return candidate, err
	}
	if err := mounted.publish(ctx, vm); err != nil {
		err = errors.Join(err, discardUnpublishedMountedData(ctx, vm, identity))
		if candidate.ZFSVolume.Valid() {
			err = errors.Join(err, discardRestoreVolume(ctx, candidate))
		}
		return Definition{}, err
	}
	return candidate, nil
}

func backupReplacementIdentity(options BackupRestoreOptions, manifest string) (string, error) {
	request, err := json.Marshal(struct {
		Replacement BackupRestoreOptions
		Backup      string
	}{options, manifest})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(request)), nil
}

func backupRestoreDefinition(point *backup.Point, options BackupRestoreOptions, groups string) (Definition, error) {
	var original Definition
	if err := json.Unmarshal(point.Manifest.Definition, &original); err != nil || original.Validate() != nil ||
		original.ID != point.Manifest.VMID || original.SystemDiskBytes() != point.Manifest.VirtualBytes {
		return Definition{}, backup.ErrIntegrity
	}
	if options.VMID == original.ID && options.ReplaceRevision == "" {
		return Definition{}, errors.New("specify a new VM identifier for this restore")
	}
	var efi bool
	for _, file := range point.Manifest.Files {
		efi = efi || file.Name == backup.EFIName
		if strings.HasPrefix(file.Name, backup.TPMDirectory+"/") && !original.GuestFirmware.TPM2 {
			return Definition{}, backup.ErrIntegrity
		}
	}
	if efi != (original.GuestFirmware.Mode == FirmwareUEFI) || !backupDataDisksMatch(original.DataDisks, point.Manifest) {
		return Definition{}, backup.ErrIntegrity
	}
	vm := Definition{Version: Version, ID: options.VMID, Name: original.Name, VCPUs: original.VCPUs, CPUTopology: original.CPUTopology, CPUPolicy: original.CPUPolicy, CPUHotplugCapacity: original.CPUHotplugCapacity,
		MemoryMiB: original.MemoryMiB, MemoryBalloon: original.MemoryBalloon, MemoryHotplug: original.MemoryHotplug,
		DiskGiB: 1, DiskBus: original.DiskBus, DiskLimits: original.DiskLimits,
		StartPolicy:   VMStartPolicy{DelaySeconds: original.StartPolicy.DelaySeconds},
		GuestFirmware: original.GuestFirmware, GuestAgentEnabled: original.GuestAgentEnabled, BootOrder: original.BootOrder,
		NestedVirtualization: original.NestedVirtualization, NetworkHotplug: original.NetworkHotplug,
		Protection: original.Protection, NetworkVLAN: options.NetworkVLAN, NICModel: original.NICModel, NetworkEgressKBps: original.NetworkEgressKBps}
	vm.DataDiskController = original.DataDiskController
	for slot, disk := range original.DataDisks {
		if disk == (VMDataDisk{}) {
			continue
		}
		disk.ID = restoredDataDiskID(options.VMID, disk.ID)
		disk.LastResizeID = ""
		disk.StorageID = options.DataStorageID
		disk.StorageGeneration = ""
		vm.DataDisks[slot] = disk
	}
	if options.DataStorageID != "" && vm.DataDisks.mountedCount() == 0 {
		return Definition{}, errRestoreNoDataDisks
	}
	if name := strings.TrimSpace(options.Name); name != "" {
		vm.Name = name
	}
	vm.SetGuestPolicy(original.GuestPolicy)
	additional, err := restoreAdapterNetworks(original.AdditionalNetworkAdapters, options.AdditionalNetworks)
	if err != nil {
		return Definition{}, err
	}
	vm.SetAdditionalNetworkAdapters(additional)
	vm.setDataDiskConnectionVersion()
	vm.NetworkGeneration = options.NetworkGeneration
	if vm.NetworkVLAN != 0 && vm.NetworkGeneration == "" {
		group, err := network.Group(groups, vm.NetworkVLAN)
		if err != nil {
			return Definition{}, err
		}
		vm.NetworkGeneration = group.Generation
	}
	if err := vm.Validate(); err != nil {
		return Definition{}, err
	}
	if !AvailableGuestFirmware().Supports(vm.GuestFirmware) {
		return Definition{}, ErrImportUnavailable
	}
	return vm, nil
}

func backupDataDisksMatch(disks VMDataDisks, manifest backup.Manifest) bool {
	saved, err := manifest.DataDiskSummaries()
	if err != nil {
		return false
	}
	for _, disk := range saved {
		configured := disks[disk.Slot-1]
		if configured.ID != disk.ID || configured.SizeGiB != disk.SizeGiB {
			return false
		}
	}
	count := 0
	for _, disk := range disks {
		if disk != (VMDataDisk{}) {
			count++
		}
	}
	return len(saved) == count
}

func restoredDataDiskID(vmID, sourceID string) string {
	id := sha256.Sum256([]byte("bbhyper-data-disk-restore:" + vmID + ":" + sourceID))
	id[6] = id[6]&0x0f | 0x80
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:16])
}

func restoreBackupFiles(ctx context.Context, point *backup.Point, vm Definition, stage string, restoreSystem bool, mounted mountedDataTargets) (DiskConversion, error) {
	var original Definition
	if err := json.Unmarshal(point.Manifest.Definition, &original); err != nil ||
		!backupDataDisksMatch(original.DataDisks, point.Manifest) {
		return DiskConversion{}, backup.ErrIntegrity
	}
	dataDisks := make(map[string]VMDataDisk)
	for slot, disk := range original.DataDisks {
		if disk != (VMDataDisk{}) {
			expected := vm.DataDisks[slot]
			if !expected.Valid() || expected.Slot != disk.Slot || expected.SizeGiB != disk.SizeGiB || expected.Disconnected != disk.Disconnected ||
				expected.ID != restoredDataDiskID(vm.ID, disk.ID) {
				return DiskConversion{}, backup.ErrIntegrity
			}
			entry, _, err := point.Manifest.DiskFile(disk.ID)
			if err != nil {
				return DiskConversion{}, err
			}
			dataDisks[entry.Name] = expected
		}
	}
	root, err := os.OpenRoot(stage)
	if err != nil {
		return DiskConversion{}, err
	}
	defer root.Close()
	if vm.GuestFirmware.TPM2 {
		if err := root.Mkdir(backup.TPMDirectory, 0700); err != nil {
			return DiskConversion{}, err
		}
	}
	var result DiskConversion
	for _, entry := range point.Manifest.Files {
		if entry.Name == backup.DiskName || entry.Name == backup.DiskIndexName {
			if !restoreSystem {
				continue
			}
			result, err = restoreBackupDisk(ctx, point, entry, point.Manifest.VirtualBytes, backupDiskOutput{path: filepath.Join(stage, backup.DiskName)})
			if err != nil {
				return DiskConversion{}, err
			}
			continue
		}
		disk, isData := dataDisks[entry.Name]
		if _, indexed := point.Manifest.IndexedDiskCapacity(entry.Name); indexed {
			if !isData {
				return DiskConversion{}, backup.ErrIntegrity
			}
			if disk.StorageID != "" {
				target := mounted[disk.mountedLocation()]
				if target == nil {
					return DiskConversion{}, ErrVMDataDiskConflict
				}
				err = target.stageIndexedDisk(ctx, point, entry, disk)
			} else {
				err = restoreIndexedDataDisk(ctx, point, entry, disk, root)
			}
			if err != nil {
				return DiskConversion{}, err
			}
			continue
		}
		file, err := point.OpenVerified(ctx, entry)
		if err != nil {
			return DiskConversion{}, err
		}
		target := entry.Name
		if isData && disk.StorageID != "" {
			target := mounted[disk.mountedLocation()]
			if target == nil {
				file.Close()
				return DiskConversion{}, ErrVMDataDiskConflict
			}
			err := target.stageDisk(ctx, file, entry, disk)
			file.Close()
			if err != nil {
				return DiskConversion{}, err
			}
			continue
		}
		if isData {
			target = disk.fileName()
		}
		err = copyBackupFile(ctx, root, target, file, entry.Bytes)
		if err == nil {
			err = backup.CheckFile(ctx, file, entry)
		}
		file.Close()
		if err != nil {
			return DiskConversion{}, err
		}
		if isData {
			if err := verifyRestoredVMDataDisk(root, disk); err != nil {
				return DiskConversion{}, err
			}
		}
	}
	if vm.GuestFirmware.TPM2 {
		if err := syncBackupTPMDirectory(root); err != nil {
			return DiskConversion{}, err
		}
	}
	if err := prepareGuestFirmware(stage, vm.GuestFirmware); err != nil {
		return DiskConversion{}, err
	}
	return result, nil
}

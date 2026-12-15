package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
	"virtualization-platform/network-engine"
)

const importJobs = DefinitionsDir + "/.import-jobs"

func VMImportReady() bool {
	if !trustedImportDir(DiskImportInbox) {
		return false
	}
	for _, path := range []string{diskConverter, imageTool, "/etc/systemd/system/" + importJobUnit + ".service"} {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func PreviewDiskImport(ctx context.Context, name string) (DiskImportSource, error) {
	if !VMImportReady() {
		return DiskImportSource{}, ErrImportUnavailable
	}
	format := DiskImportSourceFormat(name)
	if format == "xva" {
		return previewXVA(ctx, filepath.Join(DiskImportInbox, name))
	}
	if packagedImport(format) {
		return previewOVFExport(ctx, diskImportOrigin{Path: filepath.Join(DiskImportInbox, name), Format: format})
	}
	driver, err := diskImportDriver(format)
	if err != nil {
		return DiskImportSource{}, ErrImportFormat
	}
	file, before, err := openImportDisk(filepath.Join(DiskImportInbox, name))
	if err != nil {
		return DiskImportSource{}, err
	}
	defer file.Close()
	if before.Uid != 0 || before.Mode&0022 != 0 {
		return DiskImportSource{}, ErrImportSource
	}
	image, err := inspectImportDisk(ctx, []*os.File{file}, driver, importSource, importSource)
	if err != nil {
		if ctx.Err() != nil {
			return DiskImportSource{}, ctx.Err()
		}
		return DiskImportSource{}, fmt.Errorf("%w: %w", ErrImportFormat, err)
	}
	reference := DiskImportSource{Name: name, Revision: importDiskRevision(before), VirtualBytes: image.VirtualSize}
	if !reference.Valid() || (format == "raw" && uint64(before.Size) != image.VirtualSize) {
		return DiskImportSource{}, ErrImportFormat
	}
	var after unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &after); err != nil {
		return DiskImportSource{}, err
	}
	if reference.Revision != importDiskRevision(after) {
		return DiskImportSource{}, ErrImportChanged
	}
	return reference, nil
}

func PreviewVMImportExport(ctx context.Context, source VMImportExport) (DiskImportSource, error) {
	if !source.Valid() || source.HostID != "" {
		return DiskImportSource{}, ErrImportFormat
	}
	if !VMImportReady() || !VMExportReady() {
		return DiskImportSource{}, ErrImportUnavailable
	}
	return previewOVFExport(ctx, diskImportOrigin{Path: filepath.Join(VMExportDirectory, source.ID+".ova"), Format: "ova", Export: source})
}

func VMMountedDiskImportReady() bool {
	if !VMImportReady() || !mountedVMDataReady() {
		return false
	}
	unit, err := os.ReadFile("/etc/systemd/system/" + importJobUnit + ".service")
	return err == nil && strings.Contains(string(unit), "\nReadWritePaths=/etc/bbhyper/vms /var/lib/private -/mnt/bbhyper-backup-volumes\n")
}

func DispatchVMImport(ctx context.Context, id string, spec VMImportSpec) (VMImportStatus, error) {
	if !spec.Valid(id) {
		return VMImportStatus{}, ErrImportFormat
	}
	if spec.CloudInit != (CloudInit{}) && !UbuntuToolReady() {
		return VMImportStatus{}, ErrImportUnavailable
	}
	if !trustedImportDir(importJobs) && !VMImportReady() {
		return VMImportStatus{}, ErrImportUnavailable
	}
	if err := os.Mkdir(importJobs, 0700); err == nil {
		if err := SyncDefinitions(DefinitionsDir); err != nil {
			return VMImportStatus{}, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return VMImportStatus{}, err
	}
	if !trustedImportDir(importJobs) {
		return VMImportStatus{}, ErrImportUnavailable
	}
	var status VMImportStatus
	err := WithDefinitionLock(ctx, importJobs, true, func() error {
		var saved VMImportSpec
		err := readPrivateJobRecord(importJobs, id+".json", &saved)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if !VMImportReady() {
				return ErrImportUnavailable
			}
			if spec.ModernCPU && !VMModernCPUAvailable() {
				return ErrModernCPUUnavailable
			}
			if err := writePrivateJobRecord(importJobs, id+".json", spec); err != nil {
				return err
			}
		case err != nil:
			return err
		case saved != spec:
			return ErrImportConflict
		}
		err = readPrivateJobRecord(importJobs, id+".result", &status)
		if err == nil {
			if !status.ValidFor(id, spec) || (status.State != "completed" && status.State != "failed") {
				return ErrImportConflict
			}
			if spec.Source.Export.HostID != "" {
				if err := removeReceivedVMImport(ctx, id); err != nil {
					fmt.Fprintln(os.Stderr, "clean up received VM archive:", err)
				}
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if !VMImportReady() {
			return ErrImportUnavailable
		}
		if spec.SystemDiskStorageID != "" && !VMMountedDiskImportReady() {
			return ErrMountedSystemDisk
		}
		if export := spec.Source.Export; export.HostID != "" {
			offset, err := archiveOffset(id, export.Artifact.Bytes)
			if err != nil {
				return err
			}
			if offset != export.Artifact.Bytes {
				if !VMImportTransferReady() {
					return ErrImportUnavailable
				}
				return ErrImportTransfer
			}
		}
		cmd := exec.CommandContext(ctx, "/usr/bin/systemctl", "--no-block", "start", importJobUnit+id+".service")
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("queue VM import: %w: %s", err, output)
		}
		status = VMImportStatus{State: "pending"}
		return nil
	})
	return status, err
}

func RunVMImportJob(ctx context.Context, id string) error {
	if !ValidID(id) || !trustedImportDir(importJobs) || !trustedImportDir(DiskImportInbox) {
		return ErrImportUnavailable
	}
	var spec VMImportSpec
	if err := readPrivateJobRecord(importJobs, id+".json", &spec); err != nil {
		return err
	}
	if !spec.Valid(id) {
		return ErrImportFormat
	}
	var status VMImportStatus
	if err := readPrivateJobRecord(importJobs, id+".result", &status); err == nil {
		if !status.ValidFor(id, spec) || (status.State != "completed" && status.State != "failed") {
			return ErrImportConflict
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	vm := spec.Definition(id)
	if !AvailableGuestFirmware().Supports(vm.GuestFirmware) {
		status = VMImportStatus{State: "failed", ErrorCode: "vm_firmware_unavailable"}
		return writePrivateJobRecord(importJobs, id+".result", status)
	}
	if vm.ModernCPU && !VMModernCPUAvailable() {
		status = VMImportStatus{State: "failed", ErrorCode: "vm_modern_cpu_unavailable"}
		return writePrivateJobRecord(importJobs, id+".result", status)
	}
	guest, err := runVMImport(ctx, vm, spec.Source)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		status = VMImportStatus{State: "failed", ErrorCode: VMImportErrorCode(err)}
		if status.ErrorCode == "vm_import_failed" {
			fmt.Fprintln(os.Stderr, err)
		}
	} else {
		status = VMImportStatus{State: "completed", VMID: guest.ID, VirtualBytes: guest.ImportedDisk.VirtualBytes,
			SystemDiskStorageID: guest.SystemDiskStorageID}
	}
	if !status.ValidFor(id, spec) {
		return ErrImportConflict
	}
	return writePrivateJobRecord(importJobs, id+".result", status)
}

func runVMImport(ctx context.Context, vm Definition, source DiskImportSource) (Definition, error) {
	if recovery := source.Recovery; recovery != (RecoverySystemDisk{}) {
		recovery.ExpectedRevision = source.Revision
		recovery.ExpectedBytes = source.VirtualBytes
		return ReconstructVM(ctx, vm, recovery)
	}
	path := filepath.Join(DiskImportInbox, source.Name)
	if source.Export.HostID != "" {
		path = filepath.Join(vmImportArchives, vm.ID, "archive.ova")
	} else if source.Export != (VMImportExport{}) {
		path = filepath.Join(VMExportDirectory, source.Name)
	}
	origin := diskImportOrigin{Path: path, Format: DiskImportSourceFormat(source.Name),
		Revision: source.Revision, VirtualBytes: source.VirtualBytes, Export: source.Export,
		OVFModel: source.Suggested.PrimaryNICModel, OVFAdapters: source.Suggested.AdditionalNetworkAdapters}
	return importVMFromDisk(ctx, vm, origin, DefinitionsDir, "/var/lib", network.GroupsDir)
}

func VMImportErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrModernCPUUnavailable):
		return "vm_modern_cpu_unavailable"
	case errors.Is(err, ErrVMNICModelUnavailable):
		return "vm_nic_model_unavailable"
	case errors.Is(err, ErrImportUnavailable), errors.Is(err, ErrRecoveryDiskInventoryUnavailable):
		return "vm_import_unavailable"
	case errors.Is(err, ErrMountedSystemDisk), errors.Is(err, backup.ErrLocalBackupStorage):
		return "vm_import_datastore_unavailable"
	case errors.Is(err, ErrImportChanged):
		return "vm_import_changed"
	case errors.Is(err, ErrImportSource), errors.Is(err, ErrRecoverySourceMissing):
		return "vm_import_source"
	case errors.Is(err, ErrImportFormat), errors.Is(err, ErrRecoverySourceReview):
		return "vm_import_format"
	case errors.Is(err, ErrImportPackage):
		return "vm_import_package"
	case errors.Is(err, ErrImportChecksum):
		return "vm_import_checksum"
	case errors.Is(err, ErrImportTransfer):
		return "vm_import_transfer_required"
	case errors.Is(err, ErrImportConflict), errors.Is(err, ErrVMRetired), errors.Is(err, ErrVMStateLayout):
		return "vm_import_conflict"
	case errors.Is(err, ErrDiskCapacity), errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return "vm_disk_capacity"
	case errors.Is(err, network.ErrGroupChanged):
		return "port_group_plan_changed"
	default:
		return "vm_import_failed"
	}
}

func trustedImportDir(path string) bool {
	var info unix.Stat_t
	return unix.Lstat(path, &info) == nil && info.Mode&unix.S_IFMT == unix.S_IFDIR && info.Uid == 0 && info.Mode&0077 == 0
}

func readPrivateJobRecord(dir, name string, value any) error {
	return readPrivateJobRecordLimit(dir, name, value, 16*1024)
}

func readPrivateJobRecordLimit(dir, name string, value any, limit int64) error {
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > limit || info.Mode().Perm()&0077 != 0 {
		return ErrImportConflict
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func writePrivateJobRecord(dir, name string, value any) error {
	return savePrivateJobRecord(dir, name, value, false)
}

func savePrivateJobRecord(dir, name string, value any, replace bool) error {
	temp, err := os.CreateTemp(dir, ".record-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := json.NewEncoder(temp).Encode(value); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	publish := os.Link
	if replace {
		publish = os.Rename
	}
	if err := publish(temp.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	return SyncDefinitions(dir)
}

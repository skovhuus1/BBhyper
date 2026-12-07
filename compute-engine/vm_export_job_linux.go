package compute

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/unix"
	"virtualization-platform/network-engine"
)

const exportJobUnit = "bbhyper-vm-export@"
const exportJobs = DefinitionsDir + "/.export-jobs"

type exportRecord struct {
	VMExportStatus
	FileRevision string `json:"fileRevision,omitempty"`
}

func (r exportRecord) valid() bool {
	return r.VMExportStatus.Valid() && r.State != "pending" &&
		((r.State == "completed" && ValidMediaDigest(r.FileRevision)) || (r.State == "failed" && r.FileRevision == ""))
}

func VMExportReady() bool {
	for _, path := range []string{diskConverter, imageTool, "/etc/systemd/system/" + exportJobUnit + ".service"} {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func DispatchVMExport(ctx context.Context, id string, input VMExportSpec) (VMExportStatus, error) {
	if !ValidID(id) || !input.Valid() {
		return VMExportStatus{}, ErrExportConflict
	}
	if !trustedImportDir(exportJobs) {
		if !VMExportReady() {
			return VMExportStatus{}, ErrExportUnavailable
		}
		if err := os.Mkdir(exportJobs, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return VMExportStatus{}, err
		}
		if err := SyncDefinitions(DefinitionsDir); err != nil {
			return VMExportStatus{}, err
		}
		if !trustedImportDir(exportJobs) {
			return VMExportStatus{}, ErrExportConflict
		}
	}
	dir := filepath.Join(exportJobs, id)
	if !trustedImportDir(dir) {
		if !VMExportReady() {
			return VMExportStatus{}, ErrExportUnavailable
		}
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return VMExportStatus{}, err
		}
		if err := SyncDefinitions(exportJobs); err != nil {
			return VMExportStatus{}, err
		}
	}
	if !trustedImportDir(dir) {
		return VMExportStatus{}, ErrExportConflict
	}
	var status VMExportStatus
	err := WithDefinitionLock(ctx, dir, true, func() error {
		var saved VMExportSpec
		switch err := readPrivateJobRecord(dir, "request.json", &saved); {
		case errors.Is(err, os.ErrNotExist) && VMExportReady():
			if err := writePrivateJobRecord(dir, "request.json", input); err != nil {
				return err
			}
		case errors.Is(err, os.ErrNotExist):
			return ErrExportUnavailable
		case err != nil:
			return err
		case saved != input:
			return ErrExportConflict
		}
		var record exportRecord
		switch err := readPrivateJobRecord(dir, "result.json", &record); {
		case err == nil:
			if !record.valid() {
				return ErrExportConflict
			}
			status = record.VMExportStatus
			return nil
		case !errors.Is(err, os.ErrNotExist):
			return err
		}
		if !VMExportReady() {
			return ErrExportUnavailable
		}
		cmd := exec.CommandContext(ctx, "/usr/bin/systemctl", "--no-block", "start", exportJobUnit+id+".service")
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("queue VM export: %w: %s", err, output)
		}
		status = VMExportStatus{State: "pending"}
		return nil
	})
	return status, err
}

func RunVMExportJob(ctx context.Context, id string) error {
	dir := filepath.Join(exportJobs, id)
	if !ValidID(id) || !trustedImportDir(exportJobs) || !trustedImportDir(dir) || !trustedImportDir(VMExportDirectory) {
		return ErrExportUnavailable
	}
	// Each host runs one conversion at a time. Dispatch reads the per-job record
	// through a separate lock so the worker can poll a waiting export.
	return WithDefinitionLock(ctx, VMExportDirectory, true, func() error {
		var input VMExportSpec
		if err := readPrivateJobRecord(dir, "request.json", &input); err != nil {
			return err
		}
		if !input.Valid() {
			return ErrExportConflict
		}
		var saved exportRecord
		switch err := readPrivateJobRecord(dir, "result.json", &saved); {
		case err == nil:
			if !saved.valid() {
				return ErrExportConflict
			}
			return nil
		case !errors.Is(err, os.ErrNotExist):
			return err
		}
		record, err := runVMExport(ctx, filepath.Join(VMExportDirectory, id+".ova"), input)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			code := VMExportErrorCode(err)
			if code == "vm_export_failed" {
				fmt.Fprintln(os.Stderr, err)
			}
			record = exportRecord{VMExportStatus: VMExportStatus{State: "failed", ErrorCode: code}}
		}
		return writePrivateJobRecord(dir, "result.json", record)
	})
}

func runVMExport(ctx context.Context, target string, input VMExportSpec) (exportRecord, error) {
	var digest string
	if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
		result, err := exportVMRevision(ctx, input, target, DefinitionsDir, "/var/lib", network.GroupsDir)
		if err != nil {
			return exportRecord{}, err
		}
		digest = result.SHA256
	} else if err != nil {
		return exportRecord{}, err
	}
	file, info, err := openManagedVMExport(target)
	if err != nil {
		return exportRecord{}, err
	}
	defer file.Close()
	if digest == "" {
		// A restart after the atomic link can recover a completed export without
		// reopening its source or replacing the committed archive.
		hash := sha256.New()
		read, err := io.Copy(hash, &importContextReader{ctx: ctx, reader: file})
		if err != nil {
			return exportRecord{}, err
		}
		if read != info.Size {
			return exportRecord{}, io.ErrUnexpectedEOF
		}
		digest = fmt.Sprintf("%x", hash.Sum(nil))
	}
	var after unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &after); err != nil {
		return exportRecord{}, err
	}
	revision := importDiskRevision(info)
	if importDiskRevision(after) != revision {
		return exportRecord{}, ErrExportConflict
	}
	return exportRecord{VMExportStatus: VMExportStatus{State: "completed", Artifact: VMExportArtifact{Bytes: info.Size, SHA256: digest}},
		FileRevision: revision}, nil
}

func OpenVMExport(id string) (*os.File, VMExportArtifact, error) {
	file, _, artifact, err := openVMExport(id)
	return file, artifact, err
}

func openVMExport(id string) (*os.File, unix.Stat_t, VMExportArtifact, error) {
	var record exportRecord
	dir := filepath.Join(exportJobs, id)
	if !ValidID(id) || !trustedImportDir(exportJobs) || !trustedImportDir(dir) || !trustedImportDir(VMExportDirectory) {
		return nil, unix.Stat_t{}, VMExportArtifact{}, os.ErrNotExist
	}
	if err := readPrivateJobRecord(dir, "result.json", &record); err != nil {
		return nil, unix.Stat_t{}, VMExportArtifact{}, err
	}
	if !record.valid() || record.State != "completed" {
		return nil, unix.Stat_t{}, VMExportArtifact{}, os.ErrNotExist
	}
	file, info, err := openManagedVMExport(filepath.Join(VMExportDirectory, id+".ova"))
	if err != nil {
		return nil, unix.Stat_t{}, VMExportArtifact{}, err
	}
	if info.Size != record.Artifact.Bytes || importDiskRevision(info) != record.FileRevision {
		file.Close()
		return nil, unix.Stat_t{}, VMExportArtifact{}, ErrExportConflict
	}
	return file, info, record.Artifact, nil
}

func openManagedVMExport(path string) (*os.File, unix.Stat_t, error) {
	file, info, err := openImportDisk(path)
	if err == nil && (info.Uid != 0 || info.Mode&0077 != 0) {
		file.Close()
		return nil, info, ErrExportConflict
	}
	return file, info, err
}

func VMExportErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrExportChanged):
		return "vm_revision_changed"
	case errors.Is(err, ErrPowerState):
		return "vm_export_active"
	case errors.Is(err, ErrExportTPM):
		return "vm_export_tpm"
	case errors.Is(err, ErrExportDataDisks):
		return "vm_export_data_disks"
	case errors.Is(err, ErrExportSource), errors.Is(err, ErrVMStateLayout):
		return "vm_export_no_disk"
	case errors.Is(err, ErrExportConflict), errors.Is(err, ErrImportConflict):
		return "vm_export_conflict"
	case errors.Is(err, ErrExportUnavailable):
		return "vm_export_unavailable"
	case errors.Is(err, ErrDiskCapacity), errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return "vm_disk_capacity"
	case errors.Is(err, os.ErrNotExist):
		return "vm_not_found"
	default:
		return "vm_export_failed"
	}
}

//go:build linux

package compute

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backup-engine"
	"virtualization-platform/storage-engine"
)

const (
	qcowDirtyFlag    = uint64(1 << 0)
	qcowCorruptFlag  = uint64(1 << 1)
	qcowDataFileFlag = uint64(1 << 2)
)

func InspectRecoveryQCOW2(ctx context.Context, source RecoveryDiskAnalysisRequest) (RecoveryDiskAnalysis, error) {
	return inspectRecoveryQCOW2At(ctx, source, DefinitionsDir, "/var/lib", "/run")
}

func inspectRecoveryQCOW2At(ctx context.Context, source RecoveryDiskAnalysisRequest, definitions, state, runtime string) (RecoveryDiskAnalysis, error) {
	if !source.Valid() {
		return RecoveryDiskAnalysis{}, ErrRecoveryAnalysisUnavailable
	}
	file, before, err := openRecoveryAnalysisSource(ctx, source, definitions, state, runtime)
	if err != nil {
		return RecoveryDiskAnalysis{}, err
	}
	defer file.Close()

	report := recoveryQCOW2Header(file, before.Size)
	report.Source = source
	if report.Header == "standalone" {
		deadline := 4 * time.Minute
		if end, ok := ctx.Deadline(); ok {
			deadline = min(deadline, time.Until(end)-2*time.Second)
		}
		operation, cancel := context.WithTimeout(ctx, deadline)
		checkRecoveryQCOW2(operation, file, before, &report)
		if report.Check == "consistent" || report.Check == "leaked-clusters" {
			partitions := readRecoveryPartitions(operation, file, before, report.VirtualBytes)
			report.Partitions = &partitions
		}
		cancel()
	}

	current, _, err := openRecoveryAnalysisSource(ctx, source, definitions, state, runtime)
	if err != nil {
		return RecoveryDiskAnalysis{}, err
	}
	current.Close()
	return report, nil
}

func openRecoveryAnalysisSource(ctx context.Context, source RecoveryDiskAnalysisRequest, definitions, state, runtime string) (*os.File, unix.Stat_t, error) {
	var file *os.File
	var info unix.Stat_t
	err := WithDefinitionLock(ctx, definitions, false, func() error {
		inUse, err := recoveryGuestInUse(definitions, runtime, source.VMID)
		if err != nil {
			return err
		}
		if inUse {
			return ErrImportChanged
		}
		root, err := os.OpenRoot(state)
		if err != nil {
			return err
		}
		defer root.Close()
		directory, err := storage.ManagedVMStateDirectory(root, state, source.VMID)
		if err != nil {
			return err
		}
		if directory == "" {
			return ErrRecoverySourceMissing
		}
		name := "disk.qcow2"
		if source.DiskID != "" {
			name = backup.DataDiskName(source.DiskID)
		}
		relative := filepath.Join(directory, name)
		entry, err := root.Lstat(relative)
		if errors.Is(err, os.ErrNotExist) || err == nil && !entry.Mode().IsRegular() {
			return ErrRecoverySourceMissing
		}
		if err != nil {
			return err
		}
		file, err = root.OpenFile(relative, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ELOOP) {
			return ErrRecoverySourceMissing
		}
		if err != nil {
			return err
		}
		if err := unix.Fstat(int(file.Fd()), &info); err != nil {
			return err
		}
		if info.Mode&unix.S_IFMT != unix.S_IFREG || importDiskRevision(info) != source.Revision {
			return ErrImportChanged
		}
		return nil
	})
	if err != nil && file != nil {
		file.Close()
	}
	return file, info, err
}

func recoveryQCOW2Header(file *os.File, fileBytes int64) RecoveryDiskAnalysis {
	report := RecoveryDiskAnalysis{Header: "invalid", Check: "not-run"}
	var header [104]byte
	n, _ := file.ReadAt(header[:], 0)
	if n < 72 || string(header[:4]) != "QFI\xfb" {
		return report
	}
	report.Version = binary.BigEndian.Uint32(header[4:8])
	switch report.Version {
	case 2:
	case 3:
		if n < len(header) {
			return report
		}
	default:
		return report
	}

	report.VirtualBytes = binary.BigEndian.Uint64(header[24:32])
	clusterBits := binary.BigEndian.Uint32(header[20:24])
	if report.VirtualBytes == 0 || report.VirtualBytes > math.MaxInt64 || clusterBits < 9 || clusterBits > 21 {
		return report
	}
	headerBytes := uint64(72)
	var flags uint64
	if report.Version == 3 {
		headerBytes = uint64(binary.BigEndian.Uint32(header[100:104]))
		if headerBytes < 104 || headerBytes > 1<<clusterBits || headerBytes > uint64(fileBytes) {
			return report
		}
		flags = binary.BigEndian.Uint64(header[72:80])
		report.Dirty = flags&qcowDirtyFlag != 0
		report.Corrupt = flags&qcowCorruptFlag != 0
	}

	offset := binary.BigEndian.Uint64(header[8:16])
	length := uint64(binary.BigEndian.Uint32(header[16:20]))
	switch {
	case offset != 0 || length != 0:
		if length == 0 || length > 1023 || offset < headerBytes || offset > 1<<clusterBits ||
			length > (1<<clusterBits)-offset || offset+length > uint64(fileBytes) {
			return report
		}
		name := make([]byte, int(length))
		if _, err := file.ReadAt(name, int64(offset)); err != nil {
			return report
		}
		report.Header = "requires-backing"
		report.BackingName = recoveryBackingDisplayName(string(name))
	case binary.BigEndian.Uint32(header[32:36]) != 0:
		report.Header = "encrypted"
	case flags&qcowDataFileFlag != 0:
		report.Header = "external-data"
	case flags & ^(qcowDirtyFlag|qcowCorruptFlag) != 0:
		report.Header = "unsupported-features"
	default:
		report.Header = "standalone"
	}
	return report
}

func readRecoveryPartitions(ctx context.Context, file *os.File, info unix.Stat_t, capacity uint64) RecoveryPartitionTable {
	unavailable := RecoveryPartitionTable{Scheme: "unknown", State: "unavailable"}
	view, err := openBackupDiskView(ctx, openDiskImport{file: file, info: info}, "")
	if err != nil {
		return unavailable
	}
	defer view.Close()
	reader, err := openBackupNBD(ctx, view.socket, capacity)
	if err != nil {
		return unavailable
	}
	defer reader.Close()
	return inspectRecoveryPartitions(reader, capacity)
}

func recoveryAnalysisDisk(view *backupDiskView) (diskToolSandbox, string) {
	return diskToolSandbox{socketDirectory: view.work}, "nbd+unix:///?socket=" + diskToolSocketDirectory + "/" + backupViewSocket
}

func checkRecoveryQCOW2(ctx context.Context, file *os.File, info unix.Stat_t, report *RecoveryDiskAnalysis) {
	report.Check = "unavailable"
	// Export the image file's bytes as raw data. The QCOW2 parser only sees
	// the read-only export and cannot access the original file descriptor.
	view, err := openReadOnlyDiskView(ctx, openDiskImport{file: file, info: info}, "raw", "")
	if err != nil {
		return
	}
	defer view.Close()
	sandbox, source := recoveryAnalysisDisk(view)
	command := sandbox.command(ctx, nil, imageTool, "check", "--output=json", "-f", "qcow2", source)
	output, err := command.Output()
	code := 0
	if err != nil {
		var failure *exec.ExitError
		if !errors.As(err, &failure) || ctx.Err() != nil {
			return
		}
		code = failure.ExitCode()
	}
	var counts struct {
		Format      string `json:"format"`
		Errors      uint64 `json:"check-errors"`
		Corruptions uint64 `json:"corruptions"`
		Leaks       uint64 `json:"leaks"`
	}
	if json.Unmarshal(output, &counts) != nil || counts.Format != "qcow2" || counts.Errors > 0 {
		return
	}
	switch {
	case code == 0 && counts.Corruptions == 0 && counts.Leaks == 0:
		report.Check = "consistent"
	case code == 2 && counts.Corruptions > 0:
		report.Check, report.Corruptions, report.Leaks = "corrupted", counts.Corruptions, counts.Leaks
	case code == 3 && counts.Corruptions == 0 && counts.Leaks > 0:
		report.Check, report.Leaks = "leaked-clusters", counts.Leaks
	}
}

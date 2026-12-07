package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func recoveryDiskFiles(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("recovery-files", flag.ContinueOnError)
	var source compute.RecoveryDiskAnalysisRequest
	flags.StringVar(&source.VMID, "source-vm", "", "Previous VM UUID from recovery-disks")
	flags.StringVar(&source.DiskID, "disk", "", "Optional data disk UUID from recovery-disks")
	flags.StringVar(&source.Revision, "revision", "", "Observed disk revision from recovery-disks")
	device := flags.String("device", "", "Guest filesystem device reported by recovery-files")
	guestPath := flags.String("path", "/", "Absolute path within the guest filesystem")
	target := flags.String("target", "", "Absolute path of a new output file on the recovery host")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !source.Valid() {
		return errors.New("provide --source-vm, --revision and optionally --disk")
	}
	if *device == "" && (*guestPath != "/" || *target != "") {
		return errors.New("select a guest filesystem with --device")
	}
	var result any
	var err error
	switch {
	case *target != "":
		result, err = compute.RecoverDiskFile(ctx, source, *device, *guestPath, *target)
	case *device != "":
		result, err = compute.ListRecoveryDiskDirectory(ctx, source, *device, *guestPath)
	default:
		result, err = compute.ListRecoveryDiskFilesystems(ctx, source)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func recoveryBrowse(ctx context.Context, args []string) error {
	if len(args) != 0 {
		return errors.New("provide a recovery file query on standard input")
	}
	var query compute.RecoveryDiskFileQuery
	decoder := json.NewDecoder(io.LimitReader(os.Stdin, 12<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&query) != nil || decoder.Decode(new(any)) != io.EOF || !query.Valid() {
		return errors.New("invalid recovery file query")
	}
	result := compute.RecoveryDiskFileWorkerResult{}
	page, err := compute.BrowseRecoveryDisk(ctx, query)
	switch {
	case err == nil && page.ValidFor(query):
		result.Page = &page
	case err != nil:
		result.ErrorCode = recoveryGuestError(query, err)
		if result.ErrorCode == "" {
			return err
		}
	default:
		return errors.New("invalid recovery file page")
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func recoveryPrepareDownload(ctx context.Context, args []string) error {
	if len(args) != 0 {
		return errors.New("provide a recovery download request on standard input")
	}
	var input compute.RecoveryDownloadRequest
	decoder := json.NewDecoder(io.LimitReader(os.Stdin, 12<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || !input.Valid() {
		return errors.New("invalid recovery download request")
	}
	var result compute.RecoveryDownloadWorkerResult
	download, err := compute.PrepareRecoveryDownload(ctx, input)
	switch {
	case err == nil:
		result.Download = &download
	default:
		result.ErrorCode = recoveryGuestError(input.Query, err)
		if result.ErrorCode == "" {
			return err
		}
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func recoveryGuestError(query compute.RecoveryDiskFileQuery, err error) string {
	switch {
	case errors.Is(err, compute.ErrRecoveryNotRegularFile):
		return "recovery_download_not_regular"
	case query.Backup != nil:
		switch {
		case errors.Is(err, compute.ErrRecoveryBackupStageExpired):
			return "backup_file_preparation_expired"
		case errors.Is(err, backup.ErrDataDiskMissing):
			return "backup_data_disk_missing"
		case errors.Is(err, backup.ErrIntegrity):
			return "backup_catalog_integrity"
		case errors.Is(err, backup.ErrManagedRepository):
			return "backup_repository_unavailable"
		case errors.Is(err, compute.ErrRecoveryBackupPointMissing):
			return "backup_catalog_missing"
		}
	case errors.Is(err, compute.ErrImportChanged), errors.Is(err, compute.ErrRecoverySourceMissing):
		return "recovery_disk_analysis_changed"
	case errors.Is(err, compute.ErrRecoveryDiskFileFormat):
		return "recovery_disk_files_format"
	}
	return ""
}

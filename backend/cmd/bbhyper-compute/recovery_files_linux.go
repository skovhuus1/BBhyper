package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"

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
	case errors.Is(err, compute.ErrImportChanged), errors.Is(err, compute.ErrRecoverySourceMissing):
		result.ErrorCode = "recovery_disk_analysis_changed"
	case errors.Is(err, compute.ErrRecoveryDiskFileFormat):
		result.ErrorCode = "recovery_disk_files_format"
	case err != nil:
		return err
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
	case errors.Is(err, compute.ErrImportChanged), errors.Is(err, compute.ErrRecoverySourceMissing):
		result.ErrorCode = "recovery_disk_analysis_changed"
	case errors.Is(err, compute.ErrRecoveryDiskFileFormat):
		result.ErrorCode = "recovery_disk_files_format"
	case errors.Is(err, compute.ErrRecoveryNotRegularFile):
		result.ErrorCode = "recovery_download_not_regular"
	default:
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

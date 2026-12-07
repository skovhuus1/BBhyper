package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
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

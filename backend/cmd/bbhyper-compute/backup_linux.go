package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
)

func runBackup(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: bbhyper-compute backup <init|create|list|verify|restore|restore-disk|filesystems|browse|restore-file> --repository <path> [options]")
	}
	if os.Geteuid() != 0 {
		return errors.New("run the local backup and recovery commands as root")
	}
	command := args[0]
	flags := flag.NewFlagSet("backup "+command, flag.ContinueOnError)
	path := flags.String("repository", "", "Absolute path to the private backup repository")
	var id, vmID, name, expected, target, device, guestPath string
	var vlan uint
	switch command {
	case "init", "list":
	case "create":
		flags.StringVar(&id, "id", "", "Recovery point UUID to reuse when resuming")
		flags.StringVar(&vmID, "vm-id", "", "Source VM UUID")
	case "verify", "restore", "restore-disk", "filesystems", "browse", "restore-file":
		flags.StringVar(&id, "id", "", "Recovery point UUID")
		flags.StringVar(&expected, "expect-manifest", "", "Recorded recovery point SHA-256")
		if command == "restore" {
			flags.StringVar(&vmID, "vm-id", "", "New VM UUID to reuse when resuming")
			flags.StringVar(&name, "name", "", "Name of the restored VM")
			flags.UintVar(&vlan, "network-vlan", 0, "Destination port group VLAN (0 for disconnected)")
		}
		switch command {
		case "restore-disk":
			flags.StringVar(&target, "target", "", "Absolute path for the new standalone .qcow2 disk")
		case "browse", "restore-file":
			flags.StringVar(&device, "device", "", "Guest device from the filesystems command")
			if command == "browse" {
				flags.StringVar(&guestPath, "path", "/", "Absolute guest directory to browse")
			} else {
				flags.StringVar(&guestPath, "path", "", "Absolute guest file to recover")
				flags.StringVar(&target, "target", "", "Absolute path for the new recovered file")
			}
		}
	default:
		return fmt.Errorf("unknown backup command %q", command)
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || *path == "" || vlan > network.MaxVLAN ||
		(expected != "" && !compute.ValidMediaDigest(expected)) {
		return errors.New("provide a repository and valid backup options")
	}
	if command == "init" {
		return backup.Initialize(*path)
	}
	repository, err := backup.OpenRepository(*path)
	if err != nil {
		return err
	}
	defer repository.Close()
	output := json.NewEncoder(os.Stdout)
	switch command {
	case "list":
		points, err := repository.List()
		if err != nil {
			return err
		}
		return output.Encode(points)
	case "create":
		if id == "" {
			id = compute.NewID()
		}
		if !compute.ValidID(vmID) || !backup.ValidID(id) {
			return errors.New("provide a valid source VM and recovery point UUID")
		}
		point, err := compute.BackupLocalVM(ctx, repository, vmID, id)
		if err != nil {
			return fmt.Errorf("recovery point %s: %w", id, err)
		}
		return output.Encode(point)
	}
	if !backup.ValidID(id) {
		return errors.New("provide a valid recovery point UUID")
	}
	point, err := repository.OpenPoint(id)
	if err != nil {
		return err
	}
	defer point.Close()
	if expected != "" && point.SHA256 != expected {
		return fmt.Errorf("%w: expected recovery point digest does not match", backup.ErrIntegrity)
	}
	if command == "verify" {
		if err := point.Verify(ctx); err != nil {
			return err
		}
		return output.Encode(point.RecoveryPoint)
	}
	switch command {
	case "filesystems":
		filesystems, err := compute.ListBackupFilesystems(ctx, point)
		if err != nil {
			return err
		}
		return output.Encode(filesystems)
	case "browse":
		entries, err := compute.ListBackupDirectory(ctx, point, device, guestPath)
		if err != nil {
			return err
		}
		return output.Encode(entries)
	case "restore-file":
		file, err := compute.RestoreLocalBackupFile(ctx, point, device, guestPath, target)
		if err != nil {
			return fmt.Errorf("restore file from recovery point %s: %w", id, err)
		}
		return output.Encode(struct {
			RecoveryPointID string `json:"recoveryPointId"`
			ManifestSHA256  string `json:"manifestSha256"`
			Target          string `json:"target"`
			compute.RecoveredFile
		}{RecoveryPointID: id, ManifestSHA256: point.SHA256, Target: target, RecoveredFile: file})
	case "restore-disk":
		disk, err := compute.RestoreLocalBackupDisk(ctx, point, target)
		if err != nil {
			return fmt.Errorf("restore disk from recovery point %s: %w", id, err)
		}
		return output.Encode(struct {
			RecoveryPointID string `json:"recoveryPointId"`
			ManifestSHA256  string `json:"manifestSha256"`
			Target          string `json:"target"`
			compute.DiskConversion
		}{RecoveryPointID: id, ManifestSHA256: point.SHA256, Target: target, DiskConversion: disk})
	}
	if vmID == "" {
		vmID = compute.NewID()
	}
	restored, err := compute.RestoreLocalVMBackup(ctx, point, compute.BackupRestoreOptions{
		VMID: vmID, Name: name, NetworkVLAN: uint16(vlan),
	})
	if err != nil {
		return fmt.Errorf("restore VM %s: %w", vmID, err)
	}
	return output.Encode(restored)
}

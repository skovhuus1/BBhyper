package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
)

func runBackup(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: bbhyper-compute backup <init|register|create|list|verify|verify-offsite|copy|offsite-keygen|offsite-keyring|offsite-mount|offsite-export|offsite-import|stream-export|stream-verify|stream-import|sftp-register|sftp-fetch|nfs-test|nfs-register|smb-test|smb-register|s3-test|s3-register|native-register|restore-data-stores|restore-target|restore|live-restore|resume-replacement|restore-disk|filesystems|mount-read-only|browse|restore-file|restore-test|test-results|retention> [options]")
	}
	if os.Geteuid() != 0 {
		return errors.New("run the local backup and recovery commands as root")
	}
	command := args[0]
	switch command {
	case "restore-data-stores":
		if len(args) != 1 {
			return errors.New("restore-data-stores takes no arguments")
		}
		stores, err := backup.VMDataStoreChoices(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(stores)
	case "restore-target", "resume-replacement":
		flags := flag.NewFlagSet("backup "+command, flag.ContinueOnError)
		id := flags.String("vm-id", "", "Target VM UUID")
		var revision string
		if command == "resume-replacement" {
			flags.StringVar(&revision, "replace-revision", "", "Original approved target revision")
		}
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || !compute.ValidID(*id) {
			return errors.New("provide a target VM UUID")
		}
		if command == "restore-target" {
			target, err := compute.ReadBackupReplacementTarget(ctx, *id)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(target)
		}
		vm, err := compute.ResumeBackupReplacement(ctx, *id, revision)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(vm)
	case "retention":
		return runBackupRetention(ctx, args[1:])
	case "offsite-keyring":
		flags := flag.NewFlagSet("backup "+command, flag.ContinueOnError)
		filename := flags.String("file", "", "Absolute path to the configured repository identity file")
		active := flags.String("active-key", "", "Absolute path to a private file with one new node identity")
		offline := flags.String("offline-recipient", "", "Separate public age recipient for offline recovery")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *filename == "" || (*active == "" && *offline == "") {
			return errors.New("provide the configured identity file and at least one key change")
		}
		status, err := backup.SetOffsiteRecoveryKeys(*filename, *active, *offline)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(status)
	case "offsite-mount":
		if len(args) != 2 {
			return errors.New("provide a mount point")
		}
		id, err := backup.ArchiveMountID(args[1])
		if err != nil {
			return err
		}
		_, err = fmt.Println(id)
		return err
	case "stream-export", "stream-verify", "stream-import":
		flags := flag.NewFlagSet("backup "+command, flag.ContinueOnError)
		path := flags.String("repository", "", "Local repository for export or import")
		identity := flags.String("identity", "", "Offsite age identity or keyring")
		id := flags.String("id", "", "Recovery point UUID")
		digest := flags.String("expect-manifest", "", "Recorded recovery point manifest SHA-256")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || (*path == "") != (command == "stream-verify") || *identity == "" || !backup.ValidID(*id) || !compute.ValidMediaDigest(*digest) {
			return errors.New("provide identity, id, expect-manifest and a repository only for export or import")
		}
		var repository *backup.Repository
		if *path != "" {
			var err error
			repository, err = backup.OpenRepository(*path)
			if err != nil {
				return err
			}
			defer repository.Close()
		}
		if command == "stream-export" {
			info, err := os.Stdout.Stat()
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeNamedPipe == 0 {
				return errors.New("pipe encrypted output to a media manager")
			}
			return backup.WriteArchiveStream(ctx, repository, os.Stdout, *identity, *id, *digest)
		}
		receipt, err := backup.ReadArchiveStream(ctx, repository, os.Stdin, *identity, *id, *digest)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(receipt)
	case "offsite-export":
		flags := flag.NewFlagSet("backup "+command, flag.ContinueOnError)
		path := flags.String("repository", "", "Initialized source repository")
		mount := flags.String("mount", "", "Absolute root of a distinct mounted export medium")
		mountID := flags.String("mount-id", "", "Approved Linux mount ID")
		identity := flags.String("identity", "", "Offsite age identity or keyring")
		id := flags.String("id", "", "Recovery point UUID")
		digest := flags.String("expect-manifest", "", "Recorded recovery point manifest SHA-256")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *path == "" || *mount == "" || *mountID == "" || *identity == "" || !backup.ValidID(*id) || !compute.ValidMediaDigest(*digest) {
			return errors.New("provide repository, mount, mount-id, identity, id and expect-manifest")
		}
		repository, err := backup.OpenRepository(*path)
		if err != nil {
			return err
		}
		defer repository.Close()
		receipt, err := backup.ExportMountedArchive(ctx, repository, *mount, *mountID, *identity, *id, *digest)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(receipt)
	case "offsite-import":
		flags := flag.NewFlagSet("backup "+command, flag.ContinueOnError)
		path := flags.String("repository", "", "Absolute path to the initialized local backup repository")
		archive := flags.String("archive", "", "Absolute path to the encrypted .bbh.age archive")
		identity := flags.String("identity", "", "Absolute path to the private offline age identity")
		id := flags.String("id", "", "Recorded recovery point UUID")
		digest := flags.String("expect-manifest", "", "Recorded recovery point manifest SHA-256")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *path == "" || *archive == "" || *identity == "" || !backup.ValidID(*id) || !compute.ValidMediaDigest(*digest) {
			return errors.New("provide a local repository, encrypted archive, identity file, point UUID and manifest SHA-256")
		}
		repository, err := backup.OpenRepository(*path)
		if err != nil {
			return err
		}
		defer repository.Close()
		receipt, err := backup.ImportOffsiteArchive(ctx, repository, *archive, *identity, *id, *digest)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(receipt)
	case "offsite-keygen", "sftp-keygen", "sftp-register", "nfs-test", "nfs-register", "smb-test", "smb-register", "s3-test", "s3-register", "native-register":
		flags := flag.NewFlagSet("backup "+command, flag.ContinueOnError)
		filename := flags.String("file", "", "Absolute path to the recovery key or private repository configuration")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *filename == "" {
			return errors.New("provide an absolute file path")
		}
		switch command {
		case "sftp-register":
			return backup.RegisterManagedSFTPRepository(ctx, *filename)
		case "native-register":
			result, err := backup.RegisterNativeBackupRepositoryFile(ctx, *filename)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(result)
		case "s3-test", "s3-register":
			result, err := backup.ConfigureManagedS3Repository(ctx, *filename, command == "s3-register")
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(result)
		case "nfs-test", "nfs-register", "smb-test", "smb-register":
			protocol, operation, _ := strings.Cut(command, "-")
			result, err := backup.ConfigureManagedMountedRepository(ctx, protocol, *filename, operation == "register")
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(result)
		}
		recipient, err := backup.GenerateOffsiteRecoveryKey(*filename)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(os.Stdout, recipient)
		return err
	}
	if command == "verify-offsite" {
		flags := flag.NewFlagSet("backup "+command, flag.ContinueOnError)
		source := flags.String("repository-id", "", "Registered off-site repository UUID")
		point := flags.String("id", "", "Recovery point UUID")
		digest := flags.String("expect-manifest", "", "Recorded recovery point SHA-256")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		input := backup.VerificationRequest{RepositoryID: *source, PointID: *point, ManifestSHA256: *digest, Offsite: true}
		if flags.NArg() != 0 || !input.Valid() {
			return errors.New("provide a registered off-site repository, a point UUID and a manifest SHA-256")
		}
		receipt, err := backup.VerifyManagedPoint(ctx, input)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(receipt)
	}
	if command == "copy" || command == "sftp-fetch" {
		flags := flag.NewFlagSet("backup "+command, flag.ContinueOnError)
		source := flags.String("source-id", "", "Registered source repository UUID")
		destination := flags.String("destination-id", "", "Registered destination repository UUID")
		point := flags.String("id", "", "Recovery point UUID")
		digest := flags.String("expect-manifest", "", "Recorded recovery point SHA-256")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		input := backup.CopyRequest{VerificationRequest: backup.VerificationRequest{
			RepositoryID: *source, PointID: *point, ManifestSHA256: *digest,
		}, DestinationRepositoryID: *destination}
		if flags.NArg() != 0 || !input.Valid() {
			return errors.New("provide different registered repositories, a point UUID and a manifest SHA-256")
		}
		copyPoint := backup.CopyManagedPoint
		if command == "sftp-fetch" {
			copyPoint = backup.FetchManagedSFTPPoint
		}
		receipt, err := copyPoint(ctx, input)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(receipt)
	}
	flags := flag.NewFlagSet("backup "+command, flag.ContinueOnError)
	path := flags.String("repository", "", "Absolute path to the private backup repository")
	var id, vmID, name, expected, target, device, guestPath, repositoryID, diskID, pool, dataStorage, replaceRevision string
	var vlan uint
	var adapterMappings []network.VMNetworkMapping
	var check compute.RestoreCheckOptions
	switch command {
	case "init", "list":
	case "register":
		flags.StringVar(&id, "id", "", "Stable repository UUID")
		flags.StringVar(&name, "name", "", "Repository name shown in management")
	case "create":
		flags.StringVar(&id, "id", "", "Recovery point UUID to reuse when resuming")
		flags.StringVar(&vmID, "vm-id", "", "Source VM UUID")
	case "verify", "live-restore", "restore", "restore-disk", "filesystems", "mount-read-only", "browse", "restore-file", "restore-test", "test-results":
		flags.StringVar(&id, "id", "", "Recovery point UUID")
		flags.StringVar(&expected, "expect-manifest", "", "Recorded recovery point SHA-256")
		if command == "live-restore" {
			flags.StringVar(&target, "target", "", "Private recovery directory")
		}
		if command == "restore" {
			flags.StringVar(&vmID, "vm-id", "", "VM UUID, new by default")
			flags.StringVar(&replaceRevision, "replace-revision", "", "Approve overwriting the existing VM at this revision")
			flags.StringVar(&name, "name", "", "Name of the restored VM")
			flags.UintVar(&vlan, "network-vlan", 0, "Destination port group VLAN (0 for disconnected)")
			flags.StringVar(&pool, "zfs-pool-guid", "", "Destination OpenZFS pool GUID for the system disk")
			flags.StringVar(&dataStorage, "data-storage-id", "", "Mounted datastore UUID for the new VM's data disks")
			flags.Func("network-adapter", "Destination for an additional adapter as slot:VLAN (0 for disconnected, repeatable)", func(value string) error {
				slotText, vlanText, split := strings.Cut(value, ":")
				slot, slotErr := strconv.ParseUint(slotText, 10, 8)
				vlan, vlanErr := strconv.ParseUint(vlanText, 10, 16)
				if !split || slotErr != nil || vlanErr != nil || slot == 0 || slot > network.MaxAdditionalNetworkAdapterSlot || vlan > network.MaxVLAN {
					return errors.New("provide a valid additional adapter slot and VLAN as slot:VLAN")
				}
				mapping := network.VMNetworkMapping{Slot: uint8(slot), VLAN: uint16(vlan)}
				adapterMappings = append(adapterMappings, mapping)
				return nil
			})
		}
		switch command {
		case "filesystems", "mount-read-only":
			flags.StringVar(&repositoryID, "repository-id", "", "Registered local backup repository UUID")
			flags.StringVar(&diskID, "disk-id", "", "Backed-up data disk UUID (omit for the system disk)")
			if command == "mount-read-only" {
				flags.StringVar(&device, "device", "", "Guest device from the filesystems command for this disk")
			}
		case "restore-test":
			flags.DurationVar(&check.Timeout, "timeout", 3*time.Minute, "Time allowed for guest boot and the optional application check")
			flags.StringVar(&check.Application, "check-program", "", "Optional program on the test guest, executed via the QEMU guest agent")
			flags.Func("check-arg", "An argument to the guest check program (repeatable)", func(value string) error {
				check.Arguments = append(check.Arguments, value)
				return nil
			})
		case "restore-disk":
			flags.StringVar(&repositoryID, "repository-id", "", "Registered local backup repository UUID")
			flags.StringVar(&diskID, "disk-id", "", "Backed-up data disk UUID (omit for the system disk)")
			flags.StringVar(&target, "target", "", "Absolute path for the new standalone .qcow2 disk")
		case "browse", "restore-file":
			flags.StringVar(&repositoryID, "repository-id", "", "Registered local backup repository UUID")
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
	if flags.NArg() != 0 || vlan > network.MaxVLAN || (diskID != "" && !backup.ValidID(diskID)) ||
		(expected != "" && !compute.ValidMediaDigest(expected)) || (dataStorage != "" && !backup.ValidID(dataStorage)) {
		return errors.New("provide a repository and valid backup options")
	}
	if replaceRevision != "" && (!compute.ValidMediaDigest(replaceRevision) || !compute.ValidID(vmID) || expected == "" || name != "" || pool != "" || dataStorage != "") {
		return errors.New("replacement requires --vm-id, --replace-revision and --expect-manifest, retaining the current name and local storage")
	}
	if (*path == "") == (repositoryID == "") {
		return errors.New("provide exactly one repository with --repository or --repository-id")
	}
	if repositoryID != "" && (!backup.ValidID(repositoryID) || !backup.ValidID(id) || expected == "") {
		return errors.New("provide a registered repository UUID, a point UUID and --expect-manifest")
	}
	if command == "mount-read-only" && (expected == "" || device == "") {
		return errors.New("mount-read-only requires --expect-manifest and --device")
	}
	if command == "init" {
		return backup.Initialize(*path)
	}
	if command == "register" {
		if err := backup.RegisterManagedRepository(backup.ManagedRepository{ID: id, Name: name, Path: *path}); err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"id": id, "name": name})
	}
	var repository *backup.Repository
	var err error
	if repositoryID != "" {
		repository, err = backup.OpenRegisteredRepository(repositoryID)
	} else {
		repository, err = backup.OpenRepository(*path)
	}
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
	case "live-restore":
		if expected == "" {
			return errors.New("provide --expect-manifest")
		}
		return compute.LiveRestore(ctx, point, target)
	case "test-results":
		reports, err := repository.RestoreReports(point)
		if err != nil {
			return err
		}
		return output.Encode(reports)
	case "restore-test":
		report, err := compute.TestLocalBackupRestore(ctx, repository, point, check)
		if report.ID != "" {
			err = errors.Join(err, output.Encode(report))
		}
		return err
	case "filesystems":
		filesystems, err := compute.ListBackupDiskFilesystems(ctx, point, diskID)
		if err != nil {
			return err
		}
		return output.Encode(filesystems)
	case "mount-read-only":
		return compute.MountBackupDiskReadOnly(ctx, point, diskID, device, func(path string) error {
			return output.Encode(struct {
				RecoveryPointID string `json:"recoveryPointId"`
				ManifestSHA256  string `json:"manifestSha256"`
				DiskID          string `json:"diskId,omitempty"`
				Device          string `json:"device"`
				Mountpoint      string `json:"mountpoint"`
			}{RecoveryPointID: id, ManifestSHA256: point.SHA256, DiskID: diskID, Device: device, Mountpoint: path})
		})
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
		disk, err := compute.RestoreBackupDisk(ctx, point, diskID, target)
		if err != nil {
			return fmt.Errorf("restore disk from recovery point %s: %w", id, err)
		}
		return output.Encode(struct {
			RecoveryPointID string `json:"recoveryPointId"`
			ManifestSHA256  string `json:"manifestSha256"`
			DiskID          string `json:"diskId,omitempty"`
			Target          string `json:"target"`
			compute.DiskConversion
		}{RecoveryPointID: id, ManifestSHA256: point.SHA256, DiskID: diskID, Target: target, DiskConversion: disk})
	}
	if vmID == "" {
		vmID = compute.NewID()
	}
	for index := range adapterMappings {
		mapping := &adapterMappings[index]
		if mapping.VLAN != 0 {
			group, err := network.Group(network.GroupsDir, mapping.VLAN)
			if err != nil {
				return fmt.Errorf("read destination port group for adapter %d: %w", mapping.Slot, err)
			}
			mapping.Generation = group.Generation
		}
	}
	mappings, err := network.NewVMNetworkMappings(adapterMappings)
	if err != nil {
		return err
	}
	restored, err := compute.RestoreLocalVMBackup(ctx, point, compute.BackupRestoreOptions{
		VMID: vmID, Name: name, NetworkVLAN: uint16(vlan), AdditionalNetworks: mappings, ZFSPoolGUID: pool,
		DataStorageID: dataStorage, ReplaceRevision: replaceRevision,
	})
	if err != nil {
		return fmt.Errorf("restore VM %s: %w", vmID, err)
	}
	return output.Encode(restored)
}

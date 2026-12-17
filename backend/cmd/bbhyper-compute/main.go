package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/host-os"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

//go:embed web_acme.py
var webACME string

//go:embed pci.py
var pciTool string

//go:embed encrypted_store.py
var encryptedStore string

//go:embed data_services.py
var dataServices string

//go:embed profile.py
var hostProfile string

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		switch {
		case errors.Is(err, compute.ErrDiskCapacity):
			os.Exit(compute.DiskCapacityExitCode)
		case errors.Is(err, compute.ErrVMHAReserve):
			os.Exit(compute.HAReserveExitCode)
		case errors.Is(err, compute.ErrVMHAAdmissionUnavailable):
			os.Exit(compute.HAAdmissionUnavailableExitCode)
		case errors.Is(err, compute.ErrVMCPUPolicyUnavailable):
			os.Exit(compute.CPUPolicyExitCode)
		case errors.Is(err, network.ErrGuestPolicyUnavailable):
			os.Exit(compute.GuestPolicyExitCode)
		case errors.Is(err, compute.ErrVMNICModelUnavailable):
			os.Exit(compute.NICModelExitCode)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if runtime.GOOS != "linux" {
		return errors.New("BBHyper Compute requires a Linux host")
	}
	if len(args) == 0 {
		return errors.New("usage: bbhyper-compute <define|convert-disk|import-vm|export-vm|recovery-disks|recovery-inspect|recovery-files|recovery-import|backup|data|pci|storage-link|encrypted-store|web-acme|metadata|guest-filesystem-snapshot|guest-filesystem-roll|guest-filesystem-restore|guest-filesystem-restore-vm|list|start|status|ubuntu-status|pause|resume|shutdown|network|container|quorum-node|cluster-membership|cluster-ha|vm-ownership-handoff|vm-ownership-activate|vm-ownership-enroll> [arguments]")
	}
	if args[0] == "storage-link" {
		return storage.StorageLinkCommand(args[1:])
	}
	if args[0] == "pci" || args[0] == "encrypted-store" || args[0] == "data" || args[0] == "web-acme" || args[0] == "host-profile" && len(args) <= 3 {
		program := hostProfile
		if args[0] == "data" {
			program = dataServices
		} else if args[0] == "encrypted-store" {
			program = encryptedStore
		} else if args[0] == "pci" {
			program = pciTool
		} else if args[0] == "web-acme" {
			program = webACME
		}
		cmd := exec.CommandContext(ctx, "/usr/bin/python3", append([]string{"-I", "-c", program}, args[1:]...)...)
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
		if args[0] == "pci" {
			cmd.Env = append(cmd.Env, "RUNTIME_DIRECTORY="+os.Getenv("RUNTIME_DIRECTORY"))
		}
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	if args[0] == "guest-health" && len(args) == 3 {
		data, err := os.ReadFile(args[2])
		if err != nil {
			return err
		}
		return compute.WatchGuest(ctx, args[1], data)
	}
	if len(args) == 2 && args[0] == "fabric" {
		return network.RunFabric(ctx, args[1])
	}
	if args[0] == "reservation" {
		if len(args) != 2 || !compute.ValidID(args[1]) {
			return errors.New("reservation requires VM UUID and JSON on stdin")
		}
		var policy compute.Reservation
		decoder := json.NewDecoder(io.LimitReader(os.Stdin, 8192))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&policy); err != nil {
			return err
		}
		if decoder.Decode(new(any)) != io.EOF {
			return errors.New("unexpected trailing data")
		}
		return compute.SetReservation(ctx, args[1], policy)
	}
	if args[0] == "template" {
		return compute.Template(ctx, args[1:])
	}
	if args[0] == "metadata" {
		return platformMetadata(ctx, args[1:])
	}
	if args[0] == "prepare-management-gateway-runtime" {
		if len(args) != 1 {
			return errors.New("management gateway runtime preparation takes no arguments")
		}
		return compute.PrepareManagementGatewayRuntime(ctx)
	}
	if args[0] == "generate-local-datastore-units" {
		if len(args) != 2 {
			return errors.New("provide a local datastore generator directory")
		}
		return storage.GenerateLocalDatastoreUnits(args[1])
	}
	switch hostos.InstallationRole() {
	case hostos.RoleBackup:
		switch args[0] {
		case "local-console", "check-backup-node", "run-backup-node":
		case "vm-autostart", "prepare-vm-transfer-runtime", "vm-shutdown-plan":
			return nil
		default:
			return errors.New("this operation is unavailable on a dedicated BBHyper backup host")
		}
	case hostos.RoleQuorum:
		switch args[0] {
		case "local-console", "run-quorum-member", "quorum-node", "cluster-membership", "vm-ownership-enroll":
		case "vm-autostart", "prepare-vm-transfer-runtime", "vm-shutdown-plan":
			return nil
		default:
			return errors.New("this operation is unavailable on a dedicated BBHyper quorum host")
		}
	}
	switch args[0] {
	case "backup-scratch":
		selected, e := compute.BackupScratch(ctx, args[1:])
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"storageId": selected})
	case "runtime-checkpoint":
		if len(args) == 5 && args[1] == "watch" {
			step, e := time.ParseDuration(args[4])
			if e != nil || step < time.Second || step > 24*time.Hour {
				return errors.New("checkpoint interval must be 1s to 24h")
			}
			for {
				if e = compute.RuntimeCheckpoint(ctx, args[2], args[3], "rotate"); e != nil {
					return e
				}
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(step):
				}
			}
		}
		if len(args) != 4 || args[1] != "save" && args[1] != "rotate" && args[1] != "restore" && args[1] != "forget" && args[1] != "takeover" && args[1] != "cancel" {
			return errors.New("usage: runtime-checkpoint save|rotate|restore|forget|takeover|cancel|watch VM_UUID CHECKPOINT_UUID [INTERVAL]")
		}
		return compute.RuntimeCheckpoint(ctx, args[2], args[3], args[1])
	case "rollout-move", "replica-release", "checkpoint-activate":
		var input compute.RolloutMove
		decoder := json.NewDecoder(io.LimitReader(os.Stdin, 4097))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || !input.Valid() {
			return compute.ErrFailoverDefinition
		}
		if args[0] == "checkpoint-activate" {
			if len(args) != 2 {
				return compute.ErrFailoverDefinition
			}
			return compute.ReceiveCheckpoint(ctx, input, args[1])
		}
		if len(args) != 1 {
			return compute.ErrFailoverDefinition
		}
		control := compute.ControlRolloutMove
		if args[0] == "replica-release" {
			control = compute.ControlReplicaRelease
		}
		result, err := control(ctx, input)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	case "replicate-local-system-disk":
		return replicateLocalSystemDisk(ctx, args[1:])
	case "local-qcow2-replica":
		return localQCOW2Replication(ctx, args[1:])
	case "replica-network-exercise":
		return replicaNetworkExercise(ctx, args[1:])
	case "replica-exercise-participant":
		if len(args) != 2 {
			return errors.New("provide a replica exercise participant UUID")
		}
		return compute.RunReplicaExerciseParticipant(ctx, args[1])
	case "replica-network-exercise-job":
		if len(args) != 2 {
			return errors.New("provide a network replica exercise UUID")
		}
		return compute.RunReplicaNetworkExercise(ctx, args[1])
	case "vm-local-replication-job":
		if len(args) != 2 {
			return errors.New("provide a local replication job identifier")
		}
		return compute.RunLocalReplicationJob(ctx, args[1])
	case "verify-local-datastore-source":
		if len(args) != 2 {
			return errors.New("provide a local datastore name")
		}
		return storage.VerifyLocalDatastoreSource(ctx, args[1])
	case "verify-local-iso-store":
		if len(args) != 2 {
			return errors.New("provide a local ISO datastore name")
		}
		return storage.VerifyLocalISOStoreSource(args[1])
	case "backup-mount-worker":
		if len(args) != 2 {
			return errors.New("provide a backup mount worker request")
		}
		return compute.RunBackupMountWorker(ctx, args[1])
	case "vm-autostart":
		return runVMAutostart(ctx, args[1:])
	case "vm-shutdown-plan":
		return runVMShutdownPlan(ctx, args[1:])
	case "check-backup-node":
		if len(args) != 1 {
			return errors.New("the backup node check takes no arguments")
		}
		return backup.CheckNativeBackupNode()
	case "run-backup-node":
		if len(args) != 1 {
			return errors.New("the backup node service takes no arguments")
		}
		return backup.RunNativeBackupNode(ctx)
	case "run-quorum-member":
		if len(args) != 1 {
			return errors.New("the quorum service takes no arguments")
		}
		return cluster.RunQuorumNode()
	case "quorum-node":
		return runQuorumNodeCommand(ctx, args[1:])
	case "cluster-membership":
		return runClusterMembership(ctx, args[1:])
	case "run-ha-heartbeat":
		if len(args) != 1 {
			return errors.New("the heartbeat service takes no arguments")
		}
		return cluster.RunHostHeartbeat(ctx)
	case "cluster-ha":
		return runClusterHA(ctx, args[1:])
	case "vm-ownership-enroll":
		if len(args) != 1 {
			return errors.New("vm-ownership-enroll reads the private enrollment bundle from standard input")
		}
		return runVMOwnershipEnrollment(ctx)
	case "vm-ownership-handoff":
		return runVMOwnershipHandoff(ctx, args[1:])
	case "vm-ownership-activate":
		return runVMOwnershipActivate(ctx, args[1:])
	case "local-console":
		if len(args) != 1 {
			return errors.New("the local console takes no arguments")
		}
		return runLocalConsole(ctx)
	case "backup-copy-job":
		if len(args) != 2 {
			return errors.New("provide a backup copy job id")
		}
		return compute.RunBackupCopy(ctx, args[1])
	case "backup-check-job":
		if len(args) != 2 {
			return errors.New("provide a backup check job id")
		}
		return compute.RunBackupCheck(ctx, args[1])
	case "replica-restore-check-job":
		if len(args) != 2 {
			return errors.New("provide a replica restore check job id")
		}
		return compute.RunReplicaRestoreCheck(ctx, args[1])
	case "backup-check-fetch":
		if len(args) != 2 {
			return errors.New("provide a backup check job id")
		}
		return compute.RunBackupCheckFetch(ctx, args[1])
	case "backup-check-remote-job":
		if len(args) != 2 {
			return errors.New("provide a backup check job id")
		}
		return compute.RunRemoteBackupCheck(ctx, args[1])
	case "backup-check-release-download":
		if len(args) != 2 {
			return errors.New("provide a backup check job id")
		}
		return compute.ReleaseBackupCheckDownload(ctx, args[1])
	case "backup-restore-job":
		if len(args) != 2 {
			return errors.New("provide a backup restore job id")
		}
		return compute.RunBackupRestore(ctx, args[1])
	case "backup-restore-fetch":
		if len(args) != 2 {
			return errors.New("provide a restore job id")
		}
		return compute.RunBackupVMRestoreFetch(ctx, args[1])
	case "backup-disk-restore-job":
		if len(args) != 2 {
			return errors.New("provide a backup disk restore job id")
		}
		return compute.RunBackupDiskRestore(ctx, args[1])
	case "backup-disk-restore-fetch":
		if len(args) != 2 {
			return errors.New("provide a backup disk restore job id")
		}
		return compute.RunBackupDiskRestoreFetch(ctx, args[1])
	case "backup-file-prepare-job":
		if len(args) != 2 {
			return errors.New("provide a backup file preparation job id")
		}
		return compute.RunBackupFilePreparation(ctx, args[1])
	case "backup-file-expire":
		if len(args) != 1 {
			return errors.New("backup file expiration takes no arguments")
		}
		return compute.ExpireBackupFilePreparations()
	case "backup-create-job":
		if len(args) != 2 {
			return errors.New("provide a backup creation job id")
		}
		return compute.RunBackupCreation(ctx, args[1])
	case "backup-tracking":
		if len(args) != 2 {
			return errors.New("provide a VM identifier")
		}
		definition, err := compute.Load(compute.DefinitionsDir, args[1])
		if err != nil {
			return err
		}
		report, err := compute.ReadBackupTracking(ctx, definition)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(report)
	case "backup-tracking-reset":
		if (len(args) != 4 && len(args) != 6) || args[3] != "--confirm" || len(args) == 6 && args[4] != "--disk" {
			return errors.New("provide a VM identifier, the backup tracking revision and --confirm, optionally followed by --disk and a disk identifier")
		}
		request := compute.BackupTrackingReset{Revision: args[2], Confirmed: true}
		if len(args) == 6 {
			request.DiskID = args[5]
			if request.DiskID == "" {
				return errors.New("provide a disk identifier after --disk")
			}
		}
		if !request.Valid(args[1]) {
			return errors.New("invalid VM or disk identifier or backup tracking revision")
		}
		report, err := compute.ResetBackupTracking(ctx, args[1], request)
		return writeBackupTrackingResetResult(report, err)
	case "backup-verify-job", "backup-verify-offsite-job":
		if len(args) != 2 {
			return errors.New("provide a backup verification job id")
		}
		return compute.RunBackupVerification(ctx, args[1], args[0] == "backup-verify-offsite-job")
	case "backup-retention-job":
		if len(args) != 2 {
			return errors.New("provide the backup retention job ID")
		}
		return compute.RunBackupRetention(ctx, args[1])
	case "guest-filesystem-snapshot":
		if len(args) != 3 {
			return errors.New("provide a VM identifier and a snapshot operation identifier")
		}
		name, err := compute.StartGuestFilesystemSnapshot(ctx, args[1], args[2])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(os.Stdout, name)
		return err
	case "guest-filesystem-roll":
		if len(args) != 5 {
			return errors.New("provide a VM identifier, snapshot operation identifier, plan identifier, and retention count")
		}
		keep, err := strconv.Atoi(args[4])
		if err != nil || keep < 1 {
			return errors.New("the snapshot retention count must be a positive integer")
		}
		name, err := compute.StartGuestFilesystemRotation(ctx, args[1], args[2], args[3], keep)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(os.Stdout, name)
		return err
	case "guest-filesystem-restore":
		if len(args) != 4 {
			return errors.New("provide a VM identifier, snapshot operation identifier, and new QCOW2 destination")
		}
		restored, err := compute.RestoreGuestFilesystemDisk(ctx, args[1], args[2], args[3])
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(restored)
	case "guest-filesystem-restore-job":
		if len(args) != 2 {
			return errors.New("provide a snapshot restore job id")
		}
		return compute.RunFilesystemSnapshotRestore(ctx, args[1])
	case "guest-filesystem-restore-vm":
		if len(args) != 6 {
			return errors.New("provide the source VM id, source revision, snapshot generation id, new VM id, and new VM name")
		}
		restored, err := compute.RestoreGuestFilesystemVM(ctx, compute.FilesystemSnapshotRestoreRequest{
			SourceVMID: args[1], SourceRevision: args[2], GenerationID: args[3], VMID: args[4], Name: args[5],
		})
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(restored)
	case "guest-filesystem-snapshot-run", "guest-filesystem-snapshot-recover":
		if len(args) != 2 {
			return errors.New("provide the validated guest filesystem snapshot job")
		}
		if args[0] == "guest-filesystem-snapshot-run" {
			return compute.RunGuestFilesystemSnapshot(ctx, args[1])
		}
		return compute.RecoverGuestFilesystemSnapshot(ctx, args[1])
	case "prepare-vm-transfer-runtime":
		if len(args) != 1 {
			return errors.New("VM transfer runtime preparation takes no arguments")
		}
		return compute.PrepareVMTransferRuntime(ctx)
	case "serve-zfs-disk":
		if len(args) != 1 {
			return errors.New("the VM disk service takes no arguments")
		}
		return compute.ServeZFSSystemDisk(ctx)
	case "vm-export-job":
		if len(args) != 2 || !compute.ValidID(args[1]) {
			return errors.New("provide a valid VM export identifier")
		}
		return compute.RunVMExportJob(ctx, args[1])
	case "vm-storage-move-job":
		if len(args) != 2 || !compute.ValidID(args[1]) {
			return errors.New("provide a valid VM storage move identifier")
		}
		return compute.RunVMStorageMoveJob(ctx, args[1])
	case "vm-import-job":
		if len(args) != 2 || !compute.ValidID(args[1]) {
			return errors.New("provide a valid VM import identifier")
		}
		return compute.RunVMImportJob(ctx, args[1])
	case "vm-import-preview":
		var source compute.DiskImportSource
		var err error
		switch len(args) {
		case 2:
			if compute.DiskImportSourceFormat(args[1]) == "" {
				return errors.New("provide a valid disk filename")
			}
			source, err = compute.PreviewDiskImport(ctx, args[1])
		case 4:
			size, parseErr := strconv.ParseInt(args[2], 10, 64)
			if parseErr != nil {
				return errors.New("provide a valid archive size")
			}
			source, err = compute.PreviewVMImportExport(ctx, compute.VMImportExport{
				ID: args[1], Artifact: compute.VMExportArtifact{Bytes: size, SHA256: args[3]},
			})
		default:
			return errors.New("provide a disk filename or an export identifier, size and digest")
		}
		if err != nil {
			return json.NewEncoder(os.Stdout).Encode(compute.DiskImportPreview{ErrorCode: compute.VMImportErrorCode(err)})
		}
		return json.NewEncoder(os.Stdout).Encode(compute.DiskImportPreview{Source: &source})
	case "import-vm":
		return importVM(ctx, args[1:])
	case "export-vm":
		return exportVM(ctx, args[1:])
	case "recovery-import":
		return reconstructVM(ctx, args[1:])
	case "recovery-files":
		return recoveryDiskFiles(ctx, args[1:])
	case "recovery-browse":
		return recoveryBrowse(ctx, args[1:])
	case "recovery-prepare-download":
		return recoveryPrepareDownload(ctx, args[1:])
	case "recovery-inspect":
		flags := flag.NewFlagSet("recovery-inspect", flag.ContinueOnError)
		var source compute.RecoveryDiskAnalysisRequest
		agentResult := flags.Bool("agent-result", false, "Return the disk report or a changed-source result for the host agent")
		flags.StringVar(&source.VMID, "source-vm", "", "Previous VM UUID from recovery-disks")
		flags.StringVar(&source.DiskID, "disk", "", "Optional data disk UUID from recovery-disks")
		flags.StringVar(&source.Revision, "revision", "", "Observed disk revision from recovery-disks")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || !source.Valid() {
			return errors.New("provide --source-vm, --revision and optionally --disk")
		}
		if *agentResult {
			// Leave time to report the header when the consistency check runs
			// past its budget, before systemd terminates the worker.
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 17*time.Second)
			defer cancel()
		}
		report, err := compute.InspectRecoveryQCOW2(ctx, source)
		if *agentResult && (errors.Is(err, compute.ErrImportChanged) || errors.Is(err, compute.ErrRecoverySourceMissing)) {
			return json.NewEncoder(os.Stdout).Encode(compute.RecoveryDiskAnalysisResult{SourceChanged: true})
		}
		if err != nil {
			return err
		}
		if *agentResult {
			return json.NewEncoder(os.Stdout).Encode(compute.RecoveryDiskAnalysisResult{Report: &report})
		}
		return json.NewEncoder(os.Stdout).Encode(report)
	case "recovery-disks":
		if len(args) != 1 {
			return errors.New("usage: bbhyper-compute recovery-disks")
		}
		inventory, err := compute.ReadRecoveryDisks(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(inventory)
	case "backup":
		return runBackup(ctx, args[1:])
	case "convert-disk":
		flags := flag.NewFlagSet("convert-disk", flag.ContinueOnError)
		var parents []string
		flags.Func("parent", "Absolute QCOW2 parent path, nearest first (repeat for every layer)", func(path string) error {
			parents = append(parents, path)
			return nil
		})
		source := flags.String("source", "", "Absolute path to the standalone source disk")
		format := flags.String("format", "", "Source format (raw, qcow2, vhd, vhdx or vmdk)")
		target := flags.String("destination", "", "Absolute path for the new QCOW2 disk")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *source == "" || *format == "" || *target == "" {
			return errors.New("provide --source, --format and --destination")
		}
		var result compute.DiskConversion
		var err error
		if len(parents) == 0 {
			result, err = compute.ConvertDisk(ctx, *source, *format, *target)
		} else if *format == "qcow2" {
			result, err = compute.ConvertQCOWChain(ctx, *source, parents, *target)
		} else {
			return errors.New("--parent requires qcow2")
		}
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	case "define":
		flags := flag.NewFlagSet("define", flag.ContinueOnError)
		definition := compute.Definition{Version: compute.Version, ID: compute.NewID()}
		flags.StringVar(&definition.Name, "name", "", "VM display name")
		flags.UintVar(&definition.VCPUs, "vcpus", 2, "Number of virtual CPUs")
		flags.Uint64Var(&definition.MemoryMiB, "ram", 2048, "VM RAM in MiB")
		flags.Uint64Var(&definition.DiskGiB, "disk", 20, "Virtual disk capacity in GiB")
		flags.StringVar(&definition.DiskBus, "disk-bus", "", "System disk controller: virtio (default) or sata")
		flags.BoolVar(&definition.ModernCPU, "modern-cpu", false, "Expose SSE4.2 and POPCNT for modern guests")
		flags.StringVar(&definition.ISO, "iso", "", "ISO filename in "+compute.MediaDir)
		flags.StringVar(&definition.ISOSHA256, "iso-sha256", "", "Verified SHA256 of the installation ISO")
		flags.BoolVar(&definition.GuestAgentEnabled, "guest-agent", false, "Attach the private QEMU Guest Agent channel")
		vlan := flags.Uint("network-vlan", 0, "Local port group VLAN (0 for disconnected)")
		ubuntuProfile := flags.String("ubuntu-profile", "", "Private JSON profile for Ubuntu Server 24.04 Autoinstall")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("unexpected VM definition arguments")
		}
		if *vlan > network.MaxVLAN {
			return errors.New("invalid VM network VLAN")
		}
		definition.NetworkVLAN = uint16(*vlan)
		definition.UbuntuAutoinstall = *ubuntuProfile != ""
		if err := definition.Validate(); err != nil {
			return err
		}
		if _, err := definition.ISOFile(compute.MediaDir); err != nil {
			return err
		}
		save := func() error {
			if definition.UbuntuAutoinstall {
				profile, err := compute.ReadUbuntuProfile(*ubuntuProfile)
				if err != nil {
					return err
				}
				if err := compute.SaveUbuntuProfile(compute.UbuntuCredentialsDir, definition.ID, profile); err != nil {
					return err
				}
			}
			return compute.Save(compute.DefinitionsDir, definition)
		}
		var err error
		if definition.NetworkVLAN != 0 {
			err = network.WithGroupLock(ctx, network.GroupsDir, func() error {
				group, err := network.Group(network.GroupsDir, definition.NetworkVLAN)
				if err != nil {
					return err
				}
				definition.NetworkGeneration = group.Generation
				return save()
			})
		} else {
			err = save()
		}
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(definition)
	case "list":
		if len(args) != 1 {
			return errors.New("list does not take arguments")
		}
		definitions, err := compute.List(compute.DefinitionsDir)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(definitions)
	case "network":
		return manageNetworks(ctx, args[1:])
	case "container":
		return manageContainers(ctx, args[1:])
	case "start", "status", "definition-revision", "ubuntu-status", "pause", "resume", "shutdown", "run", "network-up", "network-down":
		if len(args) != 2 || !compute.ValidID(args[1]) {
			return errors.New("provide a valid VM identifier")
		}
		var definition compute.Definition
		load := func() error {
			var err error
			definition, err = compute.Load(compute.DefinitionsDir, args[1])
			return err
		}
		var err error
		if args[0] == "run" || args[0] == "network-up" {
			err = compute.WithDefinitionLock(ctx, compute.DefinitionsDir, false, func() error {
				// systemd runs network-up as root before every run, including for
				// disconnected guests. A deletion racing with startup holds the
				// exclusive lock and requires the unit to be stopped or failed.
				if args[0] == "network-up" {
					retired, err := compute.DefinitionRetired(compute.DefinitionsDir, args[1])
					if err != nil {
						return err
					}
					if retired {
						return compute.ErrVMRetired
					}
					if err := compute.EnsureVMStorageMoveIdle(compute.DefinitionsDir, args[1]); err != nil {
						return err
					}
				}
				if err := load(); err != nil {
					return err
				}
				if args[0] == "network-up" {
					return compute.AuthorizeVMStartup(ctx, definition, os.Getenv("RUNTIME_DIRECTORY"))
				}
				return nil
			})
		} else {
			err = load()
		}
		if err != nil {
			return err
		}
		switch args[0] {
		case "network-up":
			recordHostVMStart(definition.ID)
			if err := compute.ApplyVMCPUPolicy(ctx, definition); err != nil {
				return err
			}
			adapters := definition.NetworkAdapters()
			if len(adapters) == 0 {
				return nil
			}
			ports := make([]network.VMPort, 0, len(adapters))
			for _, adapter := range adapters {
				if adapter.Model.Effective() != compute.NICVirtIO && !adapter.Model.Supported(ctx) {
					return compute.ErrVMNICModelUnavailable
				}
				if adapter.Connected() {
					ports = append(ports, adapter.VMPort)
				}
			}
			return network.PrepareVMPorts(ctx, definition.ID, os.Getenv("RUNTIME_DIRECTORY"), ports)
		case "network-down":
			adapters := definition.NetworkAdapters()
			if len(adapters) == 0 {
				return nil
			}
			ports := make([]network.VMPort, 0, len(adapters))
			for _, adapter := range adapters {
				if adapter.Connected() {
					ports = append(ports, adapter.VMPort)
				}
			}
			return network.ReleaseVMPorts(ctx, definition.ID, ports)
		case "run":
			err := compute.Run(ctx, definition)
			if ctx.Err() != nil {
				// systemd sent a stop signal to this supervisor. QEMU exited as
				// part of that stop, so the unit should not enter failed state.
				return nil
			}
			return err
		case "start":
			return compute.Start(ctx, definition.ID)
		case "definition-revision":
			_, err := fmt.Fprintln(os.Stdout, definition.Revision())
			return err
		case "status":
			status, err := compute.State(ctx, compute.SocketPath(definition.ID))
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(status)
		case "ubuntu-status":
			if !definition.UbuntuAutoinstall {
				return errors.New("the VM is not configured for Ubuntu Autoinstall")
			}
			phase, err := compute.UbuntuInstallation(definition.ID)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"phase": phase})
		default:
			_, err := compute.ChangePower(ctx, definition.ID, compute.PowerAction(args[0]))
			return err
		}
	default:
		return errors.New("unknown compute command")
	}
}

func writeBackupTrackingResetResult(report compute.BackupTrackingReport, err error) error {
	var result compute.BackupTrackingResetResult
	switch {
	case err == nil:
		result.Report = &report
	case errors.Is(err, compute.ErrBackupTrackingChanged):
		result.ErrorCode = "vm_backup_tracking_changed"
	case errors.Is(err, os.ErrNotExist), errors.Is(err, compute.ErrVMRetired):
		result.ErrorCode = "vm_not_found"
	case errors.Is(err, compute.ErrBackupTrackingUnsupported):
		result.ErrorCode = "vm_backup_tracking_unsupported"
	case errors.Is(err, compute.ErrPowerState), errors.Is(err, compute.ErrVMStorageMoveInProgress):
		result.ErrorCode = "vm_backup_tracking_busy"
	default:
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func manageNetworks(ctx context.Context, args []string) error {
	if len(args) == 2 && args[0] == "internet" {
		switch args[1] {
		case "dependencies":
			return compute.PrepareInternetSharingDependencies(ctx)
		case "install":
			return compute.PrepareInternetSharingRuntime(ctx)
		case "prepare":
			return network.PrepareInternetSharing(ctx)
		case "run":
			return network.RunInternetSharing(ctx)
		case "stop":
			return network.StopInternetSharing(ctx)
		}
	}
	if len(args) > 0 && args[0] == "mirror" {
		return managePortMirror(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "firewall" {
		return manageFirewall(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "evpn" {
		return manageEVPN(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "vxlan" {
		return manageVXLAN(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "shared-lan" {
		return manageSharedLAN(ctx, args[1:])
	}
	if len(args) == 1 && args[0] == "list" {
		groups, err := network.Groups(network.GroupsDir)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(groups)
	}
	if len(args) == 0 || args[0] != "define" {
		return errors.New("usage: bbhyper-compute network list | define --vlan N --name NAME | mirror preview|apply|stop | vxlan preview|apply|status | evpn config|up|down | firewall preview|check|apply|remove | shared-lan preview|apply|status|confirm|rollback | internet install|prepare|run|stop")
	}
	flags := flag.NewFlagSet("network define", flag.ContinueOnError)
	vlan := flags.Uint("vlan", 0, "Access VLAN for the port group")
	name := flags.String("name", "", "Port group name")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || *vlan > network.MaxVLAN {
		return errors.New("provide a valid VLAN and port group name")
	}
	group := network.PortGroup{VLAN: uint16(*vlan), Name: *name}
	if err := network.WithGroupLock(ctx, network.GroupsDir, func() error {
		return network.Define(network.GroupsDir, group)
	}); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(group)
}

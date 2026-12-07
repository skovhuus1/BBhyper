package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"

	"virtualization-platform/compute-engine"
)

func reconstructVM(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("recovery-import", flag.ContinueOnError)
	vm := compute.Definition{Version: compute.Version}
	var source compute.RecoverySystemDisk
	flags.StringVar(&source.VMID, "source-vm", "", "Previous VM UUID from recovery-disks")
	flags.StringVar(&source.ZFSVolume.PoolGUID, "pool-guid", "", "Source ZFS pool GUID")
	flags.StringVar(&source.ZFSVolume.VolumeGUID, "volume-guid", "", "Source ZFS volume GUID")
	flags.BoolVar(&source.ConfirmMigrationRecord, "confirm-migration-record", false, "Copy the selected migration volume from a read-only source")
	flags.StringVar(&vm.ID, "id", "", "New VM UUID to reuse when resuming")
	flags.StringVar(&vm.Name, "name", "", "Name for the reconstructed VM")
	flags.UintVar(&vm.VCPUs, "vcpus", 2, "Number of virtual CPUs")
	flags.Uint64Var(&vm.MemoryMiB, "ram", 2048, "VM RAM in MiB")
	flags.StringVar(&vm.DiskBus, "disk-bus", compute.DiskBusSATA, "System disk controller (sata or virtio)")
	flags.StringVar(&vm.GuestFirmware.Mode, "firmware", compute.FirmwareBIOS, "Guest firmware (bios or uefi)")
	flags.BoolVar(&vm.GuestFirmware.SecureBoot, "secure-boot", false, "Enable UEFI Secure Boot")
	flags.BoolVar(&vm.GuestFirmware.TPM2, "tpm2", false, "Attach a new virtual TPM 2.0")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || vm.Name == "" || !compute.ValidID(vm.ID) || !source.Valid() {
		return errors.New("provide a new VM UUID with --id, the previous UUID with --source-vm, and --name; for ZFS provide both GUIDs")
	}
	result, err := compute.ReconstructVM(ctx, vm, source)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

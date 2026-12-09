package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"

	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
)

func importVM(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("import-vm", flag.ContinueOnError)
	vm := compute.Definition{Version: compute.Version}
	flags.StringVar(&vm.ID, "id", "", "VM UUID to reuse when resuming an import")
	flags.StringVar(&vm.Name, "name", "", "VM display name")
	flags.UintVar(&vm.VCPUs, "vcpus", 2, "Number of virtual CPUs")
	flags.Uint64Var(&vm.MemoryMiB, "ram", 2048, "VM RAM in MiB")
	flags.StringVar(&vm.DiskBus, "disk-bus", compute.DiskBusSATA, "System disk controller (sata or virtio)")
	flags.BoolVar(&vm.ModernCPU, "modern-cpu", false, "Expose SSE4.2 and POPCNT for modern guests")
	flags.StringVar(&vm.GuestFirmware.Mode, "firmware", compute.FirmwareBIOS, "Guest firmware (bios or uefi)")
	flags.BoolVar(&vm.GuestFirmware.SecureBoot, "secure-boot", false, "Enable UEFI Secure Boot")
	flags.BoolVar(&vm.GuestFirmware.TPM2, "tpm2", false, "Attach a virtual TPM 2.0")
	source := flags.String("source", "", "Absolute path to the source disk or VM archive")
	format := flags.String("format", "", "Source format (raw, qcow2, vhd, vhdx, vmdk, ovf, ova or xva)")
	vlan := flags.Uint("network-vlan", 0, "Destination port group VLAN (0 for disconnected)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || vm.Name == "" || *source == "" || *format == "" || *vlan > network.MaxVLAN {
		return errors.New("provide a VM name, disk source, format and a valid destination port group")
	}
	if vm.ID == "" {
		vm.ID = compute.NewID()
	}
	vm.NetworkVLAN = uint16(*vlan)
	result, err := compute.ImportLocalVM(ctx, vm, *source, *format)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

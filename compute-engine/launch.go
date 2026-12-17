package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"virtualization-platform/network-engine"
)

const QEMU = "/usr/bin/qemu-system-x86_64"
const imageTool = "/usr/bin/qemu-img"
const systemDiskNode = "disk0"
const systemDiskDevice = "bbh-system-disk"
const zfsSystemDiskFDSet = 3
const zfsSystemDiskPath = "/dev/fdset/3"
const mirrorSpareFDSet = 4

const HAReserveExitCode = 76
const HAAdmissionUnavailableExitCode = 77
const GuestPolicyExitCode = 79

var ErrVMHAReserve = errors.New("the VM cannot start within the configured CPU and RAM budgets for HA")
var ErrVMHAAdmissionUnavailable = errors.New("the host could not verify the configured HA startup budget")

const mirrorSpareDiskPath = "/dev/fdset/4"

// Start runs the definition in its own systemd service and waits for QMP.
func Start(ctx context.Context, id string) error {
	return startVMService(ctx, id, false)
}

func checkpointGate(id string) string { return "/etc/bbhyper/checkpoint-start/" + id }

func checkpointPending(id string) (bool, error) {
	_, err := os.Lstat(checkpointGate(id))
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}

func startVMService(ctx context.Context, id string, recovery bool) error {
	if !ValidID(id) {
		return errors.New("invalid VM identifier")
	}
	if armed, e := checkpointPending(id); e != nil || armed != recovery {
		return ErrFailoverState
	}
	unit := "bbhyper-vm@" + id + ".service"
	timeout := 30 * time.Second
	if definition, err := Load(DefinitionsDir, id); err == nil {
		if err := definition.checkNestedVirtualization(); err != nil {
			return err
		}
		if definition.SystemDiskStorageID != "" {
			if err := VerifyMountedSystemDisk(ctx, definition); err != nil {
				return err
			}
		}
		if definition.UbuntuAutoinstall {
			timeout = 2 * time.Minute
		}
	}
	startup, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(startup, "/usr/bin/systemctl", "start", unit)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if startup.Err() != nil {
			return fmt.Errorf("start %s: %w", unit, startup.Err())
		}
		if reason := vmServiceStartError(startup, unit); reason != nil {
			return reason
		}
		return fmt.Errorf("start %s: %w", unit, err)
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		state, err := State(startup, SocketPath(id))
		if err == nil && recovery && !state.Running && state.State == "prelaunch" {
			return nil
		}
		if err == nil && !recovery && (state.Running || state.State == "paused" || state.State == "inmigrate") {
			return nil
		}
		if err := exec.CommandContext(startup, "/usr/bin/systemctl", "is-failed", "--quiet", unit).Run(); err == nil {
			if reason := vmServiceStartError(startup, unit); reason != nil {
				return reason
			}
			return fmt.Errorf("%s failed before QMP became ready", unit)
		}
		select {
		case <-startup.Done():
			return fmt.Errorf("%s did not report an active VM through QMP: %w", unit, startup.Err())
		case <-ticker.C:
		}
	}
}

func vmServiceStartError(ctx context.Context, unit string) error {
	output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show",
		"--property=Result,ExecMainStatus,ExecStartPre", unit).Output()
	if err != nil {
		return nil
	}
	return parseVMServiceStartError(string(output))
}

func parseVMServiceStartError(output string) error {
	var exited, diskCapacity bool
	var preflight error
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		switch {
		case line == "Result=exit-code":
			exited = true
		case line == "ExecMainStatus="+strconv.Itoa(DiskCapacityExitCode):
			diskCapacity = true
		case strings.HasPrefix(line, "ExecStartPre={ "):
			preflight = parseVMPreflightError(line)
		}
	}
	if !exited {
		return nil
	}
	if preflight != nil {
		return preflight
	}
	if diskCapacity {
		return ErrDiskCapacity
	}
	return nil
}

func parseVMPreflightError(line string) error {
	commands := strings.TrimSuffix(strings.TrimPrefix(line, "ExecStartPre={ "), " }")
	for _, command := range strings.Split(commands, " } { ") {
		var args []string
		var exited bool
		var status string
		for _, field := range strings.Split(command, " ; ") {
			key, value, _ := strings.Cut(field, "=")
			switch key {
			case "argv[]":
				args = strings.Fields(value)
			case "code":
				exited = value == "exited"
			case "status":
				status = value
			}
		}
		if !exited || len(args) != 3 || filepath.Base(args[0]) != "bbhyper-compute" || args[1] != "network-up" || !ValidID(args[2]) {
			continue
		}
		switch status {
		case strconv.Itoa(HAReserveExitCode):
			return ErrVMHAReserve
		case strconv.Itoa(HAAdmissionUnavailableExitCode):
			return ErrVMHAAdmissionUnavailable
		case strconv.Itoa(CPUPolicyExitCode):
			return ErrVMCPUPolicyUnavailable
		case strconv.Itoa(GuestPolicyExitCode):
			return network.ErrGuestPolicyUnavailable
		case strconv.Itoa(NICModelExitCode):
			return ErrVMNICModelUnavailable
		}
	}
	return nil
}

func Run(ctx context.Context, d Definition) error {
	state := os.Getenv("STATE_DIRECTORY")
	runtime := os.Getenv("RUNTIME_DIRECTORY")
	if state != "/var/lib/bbhyper-guest-"+d.ID || runtime != "/run/bbhyper-guest-"+d.ID {
		return errors.New("run the VM through its BBHyper systemd service")
	}
	if err := checkVMOwnershipPermit(d, runtime); err != nil {
		return err
	}
	if err := d.checkNestedVirtualization(); err != nil {
		return err
	}
	if d.ModernCPU {
		if err := requireModernCPU(); err != nil {
			return err
		}
	}
	if d.UbuntuAutoinstall && d.FinishedInstallation == (ISOAttachment{}) {
		if err := d.Validate(); err != nil {
			return err
		}
		if err := validateImportedDisk(state, d); err != nil {
			return err
		}
		credentials := os.Getenv("CREDENTIALS_DIRECTORY")
		if credentials == "" {
			return errors.New("systemd did not supply the Ubuntu installation credential")
		}
		// In the private systemd directory the group-read bit can be the ACL mask for this unit's dynamic UID.
		profile, err := readUbuntuCredential(filepath.Join(credentials, ubuntuCredential), 0037)
		if err != nil {
			return err
		}
		return launchUbuntu(ctx, d, profile, state, runtime, MediaDir, "kvm")
	}
	acceleration := "tcg"
	if device, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0); err == nil {
		device.Close()
		acceleration = "kvm"
	}
	return launch(ctx, d, state, runtime, MediaDir, acceleration)
}

func launch(ctx context.Context, d Definition, state, runtime, media, acceleration string) error {
	if err := d.Validate(); err != nil {
		return err
	}
	native, mounted, err := openVMDisks(ctx, d)
	if err != nil {
		return err
	}
	defer func() { closeVMDataDiskFiles(mounted) }()
	if native != nil {
		defer native.Close()
	}
	var iso string
	var external *os.File
	var files []*os.File
	if d.ExternalISO.Valid() {
		external, err = OpenExternalISO(d.ExternalISO)
		if err != nil {
			return err
		}
		defer external.Close()
		files = append(files, external)
		iso = externalISODevicePath
	} else {
		iso, err = d.ISOFile(media)
		if err != nil {
			return err
		}
	}
	if err := validateImportedDisk(state, d); err != nil {
		return err
	}
	disk := filepath.Join(state, "disk.qcow2")
	if err := prepareLaunchFirmware(state, d); err != nil {
		return err
	}
	if d.LinkedTemplate != "" {
		if _, err := os.Stat(disk); err != nil {
			return err
		}
	}
	armed, err := checkpointPending(d.ID)
	if err != nil {
		return err
	}
	if armed && (!d.Clustered() || d.Incoming.Live || d.Reservation.CPUs != "" || d.MemoryBalloon.TargetMiB != 0 || d.DiskLimits != (DiskLimits{}) || native != nil) {
		return ErrFailoverDefinition
	}
	if !armed && d.ImportedDisk == (ImportedDisk{}) && native == nil && d.RolloutDisk == "" && !d.Incoming.Live {
		if err := provisionDisk(ctx, disk, d.DiskGiB); err != nil {
			return err
		}
	}
	socket := filepath.Join(runtime, "qmp.sock")
	if d.Clustered() && !d.ZFSVolume.Valid() {
		release, err := serveRolloutWriter(socket, disk, d.ID, d.Incoming.Live, 0)
		if err != nil {
			return err
		}
		defer release()
	}
	args, err := qemuArguments(d, disk, socket, iso, acceleration)
	if err != nil {
		return err
	}
	if armed {
		args = append(args, "-S")
	}
	extra, err := pciArguments(d, pciDirectory, os.Getenv("BBHYPER_VFIO_GROUP"))
	if err != nil {
		return err
	}
	args = append(args, extra...)
	if native != nil {
		files = append(files, native)
	}
	args, dataFiles, err := prepareVMDataDiskLaunch(args, state, d, len(files), mounted)
	if err != nil {
		return err
	}
	mounted = nil
	defer closeVMDataDiskFiles(dataFiles)
	files = append(files, dataFiles...)
	if d.CloudInit != (CloudInit{}) {
		var cleanup func()
		args, cleanup, err = d.attachCloudSeed(ctx, runtime, args)
		if err != nil {
			return err
		}
		defer cleanup()
	}
	systemDisk := d.systemDiskLocation(disk)
	if d.GuestFirmware.TPM2 {
		return runWithGuestTPM(ctx, state, runtime, func(ctx context.Context) error {
			return runWithVMSettings(ctx, args, socket, systemDisk, d, files...)
		})
	}
	return runWithVMSettings(ctx, args, socket, systemDisk, d, files...)
}

func startQEMU(ctx context.Context, args []string, files ...*os.File) (*exec.Cmd, error) {
	command := qemuCommand(ctx, args)
	command.ExtraFiles = files
	return command, command.Start()
}

func runQEMU(ctx context.Context, args []string, files ...*os.File) error {
	command, err := startQEMU(ctx, args, files...)
	if err != nil {
		return err
	}
	return command.Wait()
}

func qemuCommand(ctx context.Context, args []string) *exec.Cmd {
	command := exec.CommandContext(ctx, QEMU, args...)
	command.Env = []string{"LANG=C", "LC_ALL=C", "PATH=/usr/bin:/bin"}
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	return command
}

func qemuArguments(d Definition, disk, socket, iso, acceleration string) ([]string, error) {
	if d.NestedVirtualization && acceleration != "kvm" {
		return nil, NestedVirtualizationError{Status: NestedNoKVM}
	}
	var diskJSON string
	var err error
	discard := "on"
	switch {
	case d.ZFSVolume.Valid():
		diskJSON, err = qemuBlock(systemDiskNode, "raw", "host_device", zfsSystemDiskPath, false, true)
	case d.SystemDiskStorageID != "":
		diskJSON, err = fileBlock(systemDiskNode, "qcow2", zfsSystemDiskPath, false, true)
	default:
		if !diskSupportsDiscard(disk) {
			discard = "off"
		}
		diskJSON, err = fileBlock(systemDiskNode, "qcow2", disk, false, discard == "on")
	}
	if err != nil {
		return nil, err
	}
	order := d.BootOrder
	if d.UbuntuAutoinstall && d.FinishedInstallation == (ISOAttachment{}) {
		order = ""
	}
	adapters := d.NetworkAdapters()
	// A hotplug-capable VM keeps explicit boot indexes across CD ejection
	// and live network attachment.
	reserveBootSlots := d.NetworkHotplug && order != ""
	bootIndexes := order.indexes(iso != "" || reserveBootSlots, d.HasConnectedNetworkAdapters() || reserveBootSlots)
	machine := "q35"
	if d.GuestFirmware.SecureBoot {
		machine += ",smm=on"
	}
	if d.GuestFirmware.Mode == FirmwareUEFI {
		machine += ",pflash0=bbh-ovmf-code,pflash1=bbh-ovmf-vars"
	}
	diskDevice := "virtio-blk-pci,id=" + systemDiskDevice + ",drive=" + systemDiskNode + ",discard=" + discard
	if d.DiskBus == DiskBusSATA {
		diskDevice = "ide-hd,bus=ide.0,id=" + systemDiskDevice + ",drive=" + systemDiskNode
	}
	args := []string{
		"-name", "guest=" + d.ID, "-uuid", d.ID, "-no-user-config",
		"-machine", machine, "-accel", acceleration,
		"-smp", d.qemuSMP(), "-m", d.qemuMemory(),
		"-nodefaults", "-display", "none", "-monitor", "none",
		"-qmp", "unix:" + socket + ",server=on,wait=off",
		"-serial", "unix:" + serialSocketForMonitor(socket) + ",server=on,wait=off",
		"-vnc", "unix:" + graphicalSocketForMonitor(socket),
		"-device", "VGA",
		"-device", "qemu-xhci,id=consoleusb",
		"-device", "usb-kbd,bus=consoleusb.0",
		"-device", "usb-tablet,bus=consoleusb.0",
		"-blockdev", diskJSON, "-device", diskDevice + ",bootindex=" + bootIndexes[BootDisk],
	}
	if d.Incoming.Live {
		args = append(args, "-S", "-incoming", "defer")
	}
	args = d.MemoryHotplug.launchDIMMs(args)
	if d.NestedVirtualization {
		args = append(args, "-cpu", "host")
	} else if d.ModernCPU {
		args = append(args, "-cpu", "qemu64,vmx=off,svm=off,+sse4.2,+popcnt,enforce")
	} else if acceleration == "kvm" {
		// Keep Q35's default CPU model and mask the extensions that KVM can expose.
		args = append(args, "-cpu", "qemu64,vmx=off,svm=off")
	}
	if d.MemoryBalloon.MinimumMiB != 0 {
		args = append(args, "-device", "virtio-balloon-pci,id=bbh-memory")
	}
	if d.GuestFirmware.Mode == FirmwareUEFI {
		code, _ := d.GuestFirmware.ovmf()
		codeJSON, err := fileBlock("bbh-ovmf-code", "raw", code, true, false)
		if err != nil {
			return nil, err
		}
		varsJSON, err := fileBlock("bbh-ovmf-vars", "raw", filepath.Join(filepath.Dir(disk), efiState), false, false)
		if err != nil {
			return nil, err
		}
		args = append(args, "-blockdev", codeJSON, "-blockdev", varsJSON)
		if d.GuestFirmware.SecureBoot {
			args = append(args, "-global", "driver=cfi.pflash01,property=secure,value=on")
		}
	}
	if d.GuestFirmware.TPM2 {
		tpm := filepath.Join(filepath.Dir(socket), tpmSocket)
		args = append(args, "-chardev", "socket,id=bbh-tpm,path="+tpm,
			"-tpmdev", "emulator,id=tpm0,chardev=bbh-tpm", "-device", "tpm-tis,tpmdev=tpm0")
	}
	if d.GuestAgentEnabled {
		path := strings.ReplaceAll(guestAgentSocket(socket), ",", ",,")
		args = append(args, "-chardev", "socket,id=bbh-guest-agent,path="+path+",server=on,wait=off",
			"-device", "virtio-serial-pci,id=bbh-guest-serial",
			"-device", "virtserialport,bus=bbh-guest-serial.0,chardev=bbh-guest-agent,name=org.qemu.guest_agent.0")
	}
	if len(adapters) == 0 {
		args = append(args, "-nic", "none")
	}
	if d.NetworkHotplug {
		args = addNetworkRootPorts(args)
	}
	networkBoot := bootIndexes[BootPXE]
	for _, adapter := range adapters {
		portID := network.VMPortID(d.ID, adapter.Slot)
		netdev := qemuAdapterNetdev(adapter.Slot)
		nic := string(adapter.Model.Effective())
		if adapter.Connected() {
			nic += ",netdev=" + netdev
		}
		nic += ",mac=" + network.MAC(portID)
		if d.NetworkHotplug && adapter.Model.Effective() == NICVirtIO {
			nic += ",id=" + qemuHotplugNIC(adapter.Slot) + ",bus=" + qemuNetworkRootPort(adapter.Slot) + ",addr=0x0"
		}
		if !adapter.Connected() {
			args = append(args, "-device", nic)
			continue
		}
		if networkBoot != "" {
			nic += ",bootindex=" + networkBoot
			networkBoot = ""
		}
		args = append(args, "-netdev", "tap,id="+netdev+",ifname="+network.TapName(portID)+",script=no,downscript=no",
			"-device", nic)
	}
	if iso != "" {
		mediaJSON, err := fileBlock(installationBlockNode, "raw", iso, true, false)
		if err != nil {
			return nil, err
		}
		args = append(args, "-blockdev", mediaJSON, "-device", "ide-cd,bus=ide.1,drive="+installationBlockNode+",bootindex="+bootIndexes[BootCD])
	}
	nextFD := 3
	if d.ExternalISO.Valid() {
		args = append(args, "-add-fd", "fd=3,set="+strconv.Itoa(externalISOFDSet)+",opaque="+d.ExternalISO.Revision)
		nextFD++
	}
	if d.ZFSVolume.Valid() {
		args = append(args, "-add-fd", "fd="+strconv.Itoa(nextFD)+",set="+strconv.Itoa(zfsSystemDiskFDSet)+",opaque="+d.ZFSVolume.VolumeGUID)
	} else if d.SystemDiskStorageID != "" {
		args = append(args, "-add-fd", "fd="+strconv.Itoa(nextFD)+",set="+strconv.Itoa(zfsSystemDiskFDSet)+",opaque="+d.systemDiskIdentity())
	}
	return numaArguments(args, d)
}

func fileBlock(name, driver, path string, readOnly, discard bool) (string, error) {
	return qemuBlock(name, driver, "file", path, readOnly, discard)
}

func qemuBlock(name, driver, fileDriver, path string, readOnly, discard bool) (string, error) {
	file := map[string]string{"driver": fileDriver, "filename": path}
	options := map[string]any{
		"node-name": name,
		"driver":    driver,
		"read-only": readOnly,
		"file":      file,
	}
	if discard {
		options["discard"] = "unmap"
		file["discard"] = "unmap"
	}
	data, err := json.Marshal(options)
	return string(data), err
}

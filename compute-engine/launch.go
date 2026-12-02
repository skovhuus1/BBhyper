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

// Start runs the definition in its own systemd service and waits for QMP.
func Start(ctx context.Context, id string) error {
	if !ValidID(id) {
		return errors.New("invalid VM identifier")
	}
	unit := "bbhyper-vm@" + id + ".service"
	timeout := 30 * time.Second
	if definition, err := Load(DefinitionsDir, id); err == nil && definition.UbuntuAutoinstall {
		timeout = 2 * time.Minute
	}
	startup, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(startup, "/usr/bin/systemctl", "start", unit)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if startup.Err() != nil {
			return fmt.Errorf("start %s: %w", unit, startup.Err())
		}
		if vmServiceDiskCapacity(startup, unit) {
			return ErrDiskCapacity
		}
		return fmt.Errorf("start %s: %w", unit, err)
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		state, err := State(startup, SocketPath(id))
		if err == nil && (state.Running || state.State == "paused") {
			return nil
		}
		if err := exec.CommandContext(startup, "/usr/bin/systemctl", "is-failed", "--quiet", unit).Run(); err == nil {
			if vmServiceDiskCapacity(startup, unit) {
				return ErrDiskCapacity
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

func vmServiceDiskCapacity(ctx context.Context, unit string) bool {
	output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show",
		"--property=Result", "--property=ExecMainStatus", unit).Output()
	if err != nil {
		return false
	}
	fields := strings.Split(strings.TrimSpace(string(output)), "\n")
	var exited, lowCapacity bool
	for _, field := range fields {
		exited = exited || field == "Result=exit-code"
		lowCapacity = lowCapacity || field == "ExecMainStatus="+strconv.Itoa(DiskCapacityExitCode)
	}
	return exited && lowCapacity
}

func Run(ctx context.Context, d Definition) error {
	state := os.Getenv("STATE_DIRECTORY")
	runtime := os.Getenv("RUNTIME_DIRECTORY")
	if state != "/var/lib/bbhyper-guest-"+d.ID || runtime != "/run/bbhyper-guest-"+d.ID {
		return errors.New("run the VM through its BBHyper systemd service")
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
	var iso string
	var external *os.File
	var err error
	if d.ExternalISO.Valid() {
		external, err = OpenExternalISO(d.ExternalISO)
		if err != nil {
			return err
		}
		defer external.Close()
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
	if err := prepareGuestFirmware(state, d.GuestFirmware); err != nil {
		return err
	}
	if d.ImportedDisk == (ImportedDisk{}) {
		if err := provisionDisk(ctx, disk, d.DiskGiB); err != nil {
			return err
		}
	}
	socket := filepath.Join(runtime, "qmp.sock")
	args, err := qemuArguments(d, disk, socket, iso, acceleration)
	if err != nil {
		return err
	}
	if d.GuestFirmware.TPM2 {
		return runWithGuestTPM(ctx, state, runtime, func(ctx context.Context) error {
			return runWithDiskLimits(ctx, args, socket, disk, d.DiskLimits, external)
		})
	}
	return runWithDiskLimits(ctx, args, socket, disk, d.DiskLimits, external)
}

func startQEMU(ctx context.Context, args []string, external *os.File) (*exec.Cmd, error) {
	command := qemuCommand(ctx, args)
	if external != nil {
		command.ExtraFiles = []*os.File{external}
		defer external.Close()
	}
	return command, command.Start()
}

func runQEMU(ctx context.Context, args []string) error {
	return qemuCommand(ctx, args).Run()
}

func qemuCommand(ctx context.Context, args []string) *exec.Cmd {
	command := exec.CommandContext(ctx, QEMU, args...)
	command.Env = []string{"LANG=C", "LC_ALL=C", "PATH=/usr/bin:/bin"}
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	return command
}

func qemuArguments(d Definition, disk, socket, iso, acceleration string) ([]string, error) {
	discard := "off"
	if diskSupportsDiscard(disk) {
		discard = "on"
	}
	diskJSON, err := fileBlock(systemDiskNode, "qcow2", disk, false, discard == "on")
	if err != nil {
		return nil, err
	}
	diskIndex := "1"
	if iso != "" {
		diskIndex = "2"
	}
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
		"-smp", strconv.FormatUint(uint64(d.VCPUs), 10), "-m", strconv.FormatUint(d.MemoryMiB, 10) + "M",
		"-nodefaults", "-display", "none", "-monitor", "none",
		"-qmp", "unix:" + socket + ",server=on,wait=off",
		"-serial", "unix:" + serialSocketForMonitor(socket) + ",server=on,wait=off",
		"-vnc", "unix:" + graphicalSocketForMonitor(socket),
		"-device", "VGA",
		"-device", "qemu-xhci,id=consoleusb",
		"-device", "usb-kbd,bus=consoleusb.0",
		"-device", "usb-tablet,bus=consoleusb.0",
		"-blockdev", diskJSON, "-device", diskDevice + ",bootindex=" + diskIndex,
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
	if d.NetworkVLAN == 0 {
		args = append(args, "-nic", "none")
	} else {
		args = append(args, "-netdev", "tap,id=guestnet,ifname="+network.TapName(d.ID)+",script=no,downscript=no",
			"-device", "virtio-net-pci,netdev=guestnet,mac="+network.MAC(d.ID))
	}
	if iso != "" {
		mediaJSON, err := fileBlock(installationBlockNode, "raw", iso, true, false)
		if err != nil {
			return nil, err
		}
		args = append(args, "-blockdev", mediaJSON, "-device", "ide-cd,bus=ide.1,drive="+installationBlockNode+",bootindex=1")
	}
	if d.ExternalISO.Valid() {
		args = append(args, "-add-fd", "fd=3,set="+strconv.Itoa(externalISOFDSet)+",opaque="+d.ExternalISO.Revision)
	}
	return args, nil
}

func fileBlock(name, driver, path string, readOnly, discard bool) (string, error) {
	file := map[string]string{"driver": "file", "filename": path}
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

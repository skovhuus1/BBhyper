package compute

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

const (
	FirmwareBIOS = "bios"
	FirmwareUEFI = "uefi"
	ovmfBase     = "/usr/share/OVMF/"
	swtpm        = "/usr/bin/swtpm"
	efiState     = "efi-vars.fd"
	tpmState     = "tpm"
	tpmSocket    = "tpm.sock"
	mountedBoot  = ".mounted-system-disk-boot"
)

type GuestFirmware struct {
	Mode       string `json:"mode,omitempty"`
	SecureBoot bool   `json:"secureBoot,omitempty"`
	TPM2       bool   `json:"tpm2,omitempty"`
}

func (f GuestFirmware) Valid() bool {
	return (f.Mode == "" || f.Mode == FirmwareBIOS || f.Mode == FirmwareUEFI) && (!f.SecureBoot || f.Mode == FirmwareUEFI)
}

func (f GuestFirmware) NeedsHostSupport() bool {
	return f.Mode == FirmwareUEFI || f.TPM2
}

func (f GuestFirmware) IsZero() bool {
	return (f.Mode == "" || f.Mode == FirmwareBIOS) && !f.SecureBoot && !f.TPM2
}

type GuestFirmwareSupport struct {
	UEFI       bool `json:"uefi,omitempty"`
	SecureBoot bool `json:"secureBoot,omitempty"`
	TPM2       bool `json:"tpm2,omitempty"`
}

func (s GuestFirmwareSupport) Supports(f GuestFirmware) bool {
	return (f.Mode != FirmwareUEFI || s.UEFI) && (!f.SecureBoot || s.SecureBoot) && (!f.TPM2 || s.TPM2)
}

func AvailableGuestFirmware() GuestFirmwareSupport {
	plain, secure := GuestFirmware{Mode: FirmwareUEFI}, GuestFirmware{Mode: FirmwareUEFI, SecureBoot: true}
	code, vars := plain.ovmf()
	available := regularSize(code) > 0 && regularSize(vars) > 0
	code, vars = secure.ovmf()
	executable, err := os.Stat(swtpm)
	return GuestFirmwareSupport{
		UEFI: available, SecureBoot: available && regularSize(code) > 0 && regularSize(vars) > 0,
		TPM2: err == nil && executable.Mode().IsRegular() && executable.Mode().Perm()&0111 != 0,
	}
}

func regularSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.Size()
}

func (f GuestFirmware) ovmf() (string, string) {
	if f.SecureBoot {
		return ovmfBase + "OVMF_CODE_4M.ms.fd", ovmfBase + "OVMF_VARS_4M.ms.fd"
	}
	return ovmfBase + "OVMF_CODE_4M.fd", ovmfBase + "OVMF_VARS_4M.fd"
}

func prepareGuestFirmware(state string, firmware GuestFirmware) error {
	if !firmware.NeedsHostSupport() {
		return nil
	}
	if !AvailableGuestFirmware().Supports(firmware) {
		return errors.New("the node is missing the selected guest firmware components")
	}
	root, err := os.OpenRoot(state)
	if err != nil {
		return err
	}
	defer root.Close()
	disk, err := statOptional(root, "disk.qcow2")
	if err != nil {
		return err
	}
	return prepareFirmwareState(root, firmware, disk == nil)
}

func prepareLaunchFirmware(state string, vm Definition) error {
	if vm.SystemDiskStorageID == "" {
		return prepareGuestFirmware(state, vm.GuestFirmware)
	}
	root, err := os.OpenRoot(state)
	if err != nil {
		return err
	}
	defer root.Close()
	disk, err := statOptional(root, "disk.qcow2")
	if err != nil || disk != nil {
		return errors.Join(ErrVMStateLayout, err)
	}
	if !vm.GuestFirmware.NeedsHostSupport() {
		return nil
	}
	if !AvailableGuestFirmware().Supports(vm.GuestFirmware) {
		return errors.New("the node is missing the selected guest firmware components")
	}
	record, err := statOptional(root, mountedBoot)
	if err != nil {
		return err
	}
	if record != nil && (!record.Mode().IsRegular() || record.Size() != 0 || record.Mode().Perm() != 0600) {
		return ErrVMStateLayout
	}
	if err := prepareFirmwareState(root, vm.GuestFirmware, record == nil); err != nil {
		return err
	}
	if record == nil {
		file, err := root.OpenFile(mountedBoot, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		if err := errors.Join(file.Sync(), file.Close()); err != nil {
			return err
		}
		return syncFirmwareState(root)
	}
	return nil
}

func prepareFirmwareState(root *os.Root, firmware GuestFirmware, fresh bool) error {
	if firmware.Mode == FirmwareUEFI {
		_, template := firmware.ovmf()
		if err := prepareEFIVariables(root, template, fresh); err != nil {
			return err
		}
	}
	if firmware.TPM2 {
		entry, err := statOptional(root, tpmState)
		if err != nil {
			return err
		}
		if entry == nil && fresh {
			if err := root.Mkdir(tpmState, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			entry, err = root.Lstat(tpmState)
			if err != nil {
				return err
			}
		}
		if entry == nil || !entry.IsDir() || entry.Mode().Perm()&0077 != 0 {
			return errors.New("the VM's private TPM state directory is missing or invalid")
		}
	}
	return syncFirmwareState(root)
}

func prepareEFIVariables(root *os.Root, template string, fresh bool) error {
	size := regularSize(template)
	existing, err := statOptional(root, efiState)
	if err != nil {
		return err
	}
	if existing == nil && fresh && size > 0 {
		if err := copyEFIVariables(root, template, size); err != nil {
			return err
		}
		existing, err = root.Lstat(efiState)
		if err != nil {
			return err
		}
	}
	if size == 0 || existing == nil || !existing.Mode().IsRegular() || existing.Size() != size || existing.Mode().Perm()&0077 != 0 {
		return errors.New("the VM's private EFI variables are missing or invalid")
	}
	return nil
}

func copyEFIVariables(root *os.Root, template string, size int64) error {
	source, err := os.Open(template)
	if err != nil {
		return err
	}
	defer source.Close()
	name := ".efi-" + NewID()
	temp, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(name)
	defer temp.Close()
	if count, err := io.Copy(temp, source); err != nil || count != size {
		return errors.New("could not initialize the VM's EFI variables")
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := root.Link(name, efiState); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func syncFirmwareState(root *os.Root) error {
	directory, err := root.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func runWithGuestTPM(ctx context.Context, state, runtime string, run func(context.Context) error) error {
	return runWithGuestTPMCommand(ctx, state, runtime, run, func(ctx context.Context, executable string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return cmd
	})
}

func runWithGuestTPMCommand(ctx context.Context, state, runtime string, run func(context.Context) error, command func(context.Context, string, ...string) *exec.Cmd) error {
	socket := filepath.Join(runtime, tpmSocket)
	if entry, err := os.Lstat(socket); err == nil {
		if entry.Mode()&os.ModeSocket == 0 {
			return errors.New("the VM's TPM socket path is occupied")
		}
		if err := os.Remove(socket); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := command(child, swtpm, "socket", "--tpm2", "--tpmstate", "dir="+filepath.Join(state, tpmState),
		"--ctrl", "type=unixio,path="+socket+",mode=0600")
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start the VM's TPM emulator: %w", err)
	}
	tpmDone := make(chan struct{})
	var tpmErr error
	go func() {
		tpmErr = cmd.Wait()
		close(tpmDone)
	}()
	if err := waitForGuestTPM(child, socket, tpmDone); err != nil {
		cancel()
		<-tpmDone
		if tpmErr != nil && errors.Is(err, errGuestTPMStopped) {
			return guestTPMExit(ctx, tpmErr)
		}
		return err
	}
	vmDone := make(chan error, 1)
	go func() { vmDone <- run(child) }()
	select {
	case err := <-vmDone:
		cancel()
		<-tpmDone
		return err
	case <-tpmDone:
		if tpmErr == nil {
			// QEMU may finish shutting down the TPM before its own process exits.
			grace := time.NewTimer(10 * time.Second)
			defer grace.Stop()
			select {
			case err := <-vmDone:
				return err
			case <-ctx.Done():
			case <-grace.C:
			}
		}
		cancel()
		<-vmDone
		return guestTPMExit(ctx, tpmErr)
	}
}

var errGuestTPMStopped = errors.New("the VM's TPM emulator stopped")

func waitForGuestTPM(ctx context.Context, socket string, exited <-chan struct{}) error {
	ready, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if entry, err := os.Lstat(socket); err == nil && entry.Mode()&os.ModeSocket != 0 {
			return nil
		}
		select {
		case <-ready.Done():
			return fmt.Errorf("the VM's TPM socket did not become ready: %w", ready.Err())
		case <-exited:
			return errGuestTPMStopped
		case <-ticker.C:
		}
	}
}

func guestTPMExit(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("the VM's TPM emulator stopped: %w", err)
	}
	return errGuestTPMStopped
}

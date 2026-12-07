package compute

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const RetiredDefinitions = ".deleted"

var ErrVMRetired = errors.New("the VM identifier is retired")
var ErrVMStateLayout = errors.New("the VM state directory does not match the managed layout")

func DefinitionRetired(dir, id string) (bool, error) {
	if !ValidID(id) {
		return false, ErrVMStateLayout
	}
	_, err := os.Lstat(filepath.Join(dir, RetiredDefinitions, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func SystemDiskPath(id string) string {
	return "/var/lib/bbhyper-guest-" + id + "/disk.qcow2"
}

type ManagedVMState struct {
	Directory          bool
	Disk               bool
	DiskAllocatedBytes *int64
	directoryPath      string
	diskPath           string
}

// InspectVMState recognizes the regular and DynamicUser layouts. It never follows
// a guest-controlled link when deciding whether BBHyper owns the disk.
func InspectVMState(directory, id string) (ManagedVMState, error) {
	if !ValidID(id) {
		return ManagedVMState{}, ErrVMStateLayout
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return ManagedVMState{}, err
	}
	defer root.Close()
	target, err := managedVMStateDirectory(root, directory, id)
	if err != nil || target == "" {
		return ManagedVMState{}, err
	}
	diskPath := filepath.Join(target, "disk.qcow2")
	disk, err := statOptional(root, diskPath)
	if err != nil {
		return ManagedVMState{}, err
	}
	if disk != nil && !disk.Mode().IsRegular() {
		return ManagedVMState{}, ErrVMStateLayout
	}
	result := ManagedVMState{Directory: true, Disk: disk != nil, directoryPath: filepath.Join(directory, target)}
	if disk != nil {
		result.DiskAllocatedBytes = allocatedDiskBytes(disk)
		result.diskPath = filepath.Join(directory, diskPath)
	}
	return result, nil
}

func managedVMStateDirectory(root *os.Root, directory, id string) (string, error) {
	name := "bbhyper-guest-" + id
	private := filepath.Join("private", name)
	public, err := statOptional(root, name)
	if err != nil {
		return "", err
	}
	privateParent, err := statOptional(root, "private")
	if err != nil {
		return "", err
	}
	if privateParent != nil && !privateParent.IsDir() {
		return "", ErrVMStateLayout
	}
	privateInfo, err := statOptional(root, private)
	if err != nil {
		return "", err
	}
	target := name
	switch {
	case public == nil || public.Mode()&os.ModeSymlink != 0:
		if public != nil {
			link, err := root.Readlink(name)
			if err != nil {
				return "", err
			}
			if link != private && link != filepath.Join(directory, private) {
				return "", ErrVMStateLayout
			}
		}
		if privateInfo == nil {
			return "", nil
		}
		if !privateInfo.IsDir() {
			return "", ErrVMStateLayout
		}
		target = private
	case !public.IsDir() || privateInfo != nil:
		return "", ErrVMStateLayout
	}
	return target, nil
}

func statOptional(root *os.Root, path string) (os.FileInfo, error) {
	info, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return info, err
}

func VMStateCleanable(ctx context.Context, id string) error {
	if !ValidID(id) {
		return ErrVMStateLayout
	}
	output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "--property=StateDirectory", "--value", "bbhyper-vm@"+id+".service").Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(output)) != "bbhyper-guest-"+id {
		return ErrVMStateLayout
	}
	return nil
}

func CleanVMState(ctx context.Context, id string) error {
	if err := VMStateCleanable(ctx, id); err != nil {
		return err
	}
	state, err := InspectVMState("/var/lib", id)
	if err != nil {
		return err
	}
	if state.Directory {
		power, err := PowerState(ctx, id)
		if err != nil {
			return err
		}
		if power == "failed" {
			// The deletion caller already holds the exclusive definition lock.
			power, err = changePower(ctx, id, PowerForceStop)
			if err != nil {
				return err
			}
		}
		if power != "stopped" {
			return ErrPowerState
		}
		if err := cleanSystemdVMState(ctx, id); err != nil {
			return err
		}
	}
	if err := SyncDefinitions("/var/lib/private"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return SyncDefinitions("/var/lib")
}

func RemoveUbuntuCredential(directory, id string) error {
	if !ValidID(id) {
		return ErrVMStateLayout
	}
	err := os.Remove(ubuntuCredentialPath(directory, id))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := SyncDefinitions(directory); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

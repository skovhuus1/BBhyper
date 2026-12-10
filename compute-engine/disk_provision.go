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
	"syscall"
)

var (
	ErrDiskCapacity      = errors.New("insufficient space to create the system disk")
	ErrMountedSystemDisk = errors.New("the selected datastore or its VM system disk is unavailable or has changed")
)

// DiskCapacityExitCode carries a capacity refusal across the VM systemd unit.
const DiskCapacityExitCode = 75

func provisionDisk(ctx context.Context, disk string, size uint64) error {
	return provisionDiskWithSetup(ctx, disk, size, nil)
}

func provisionDiskWithSetup(ctx context.Context, disk string, size uint64, prepare func(*os.File) error) (err error) {
	defer func() {
		if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
			err = fmt.Errorf("%w: %w", ErrDiskCapacity, err)
		}
	}()
	info, err := os.Lstat(disk)
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() < 4 {
			return errors.New("invalid VM disk file")
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !ValidDiskGiB(size) {
		return errors.New("invalid VM disk capacity")
	}
	directory := filepath.Dir(disk)
	virtual := strconv.FormatUint(size<<30, 10)
	required, err := requiredDiskBytes(ctx, virtual)
	if err != nil {
		return err
	}
	if err := checkDiskCapacity(directory, required); err != nil {
		return err
	}
	temp, err := os.CreateTemp(directory, ".qcow2-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := createEmptyQCOW2(ctx, temp.Name(), virtual, required); err != nil {
		return err
	}
	if prepare != nil {
		if err := prepare(temp); err != nil {
			return err
		}
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Link(temp.Name(), disk); err != nil {
		return err
	}
	if err := os.Remove(temp.Name()); err != nil {
		return err
	}
	return SyncDefinitions(directory)
}

func createEmptyQCOW2(ctx context.Context, path, virtual string, required uint64) error {
	return createEmptyQCOW2On(ctx, path, filepath.Dir(path), virtual, required)
}

func createEmptyQCOW2On(ctx context.Context, path, directory, virtual string, required uint64, files ...*os.File) error {
	command := exec.CommandContext(ctx, imageTool, "create", "-f", "qcow2", "-o", "preallocation=off", path, virtual)
	command.ExtraFiles = files
	if message, err := command.CombinedOutput(); err != nil {
		if capacityErr := checkDiskCapacity(directory, required); errors.Is(capacityErr, ErrDiskCapacity) {
			return capacityErr
		}
		return fmt.Errorf("create VM disk: %w: %s", err, message)
	}
	return nil
}

func requiredDiskBytes(ctx context.Context, virtual string) (uint64, error) {
	cmd := exec.CommandContext(ctx, imageTool, "measure", "--output=json", "-O", "qcow2", "-o", "preallocation=off", "--size", virtual)
	output, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("measure VM disk: %w", err)
	}
	return parseDiskMeasurement(output)
}

func parseDiskMeasurement(output []byte) (uint64, error) {
	var measured struct {
		Required uint64 `json:"required"`
		Full     uint64 `json:"fully-allocated"`
	}
	if err := json.Unmarshal(output, &measured); err != nil || measured.Required == 0 || measured.Required > measured.Full {
		return 0, errors.New("qemu-img did not report a valid required size")
	}
	return measured.Required, nil
}

func checkDiskCapacity(directory string, required uint64) error {
	available, err := diskAvailableBytes(directory)
	if err != nil {
		return fmt.Errorf("check system disk file system: %w", err)
	}
	if available < required {
		return fmt.Errorf("%w: %d bytes required, %d available", ErrDiskCapacity, required, available)
	}
	return nil
}

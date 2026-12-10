//go:build linux

package compute

import (
	"context"
	"encoding/json"
	"os"
)

// applyLiveDataDisk reconciles staged QMP commands without replacing a
// descriptor, block node or device from a different disk. The caller must
// serialize definition edits and supply the verified disk on a fresh handle.
func applyLiveDataDisk(ctx context.Context, socket string, disk VMDataDisk, openDisk func() (*os.File, error)) error {
	if !disk.Valid() {
		return ErrVMDataDiskConflict
	}
	state, err := observeLiveDataDisk(ctx, socket, disk)
	if err != nil || state.attached {
		return err
	}
	var file *os.File
	if !state.descriptor {
		file, err = openDisk()
		if err != nil {
			return err
		}
		defer file.Close()
	}
	block, err := disk.blockOptions()
	if err != nil {
		return err
	}
	err = withMonitor(ctx, socket, func(m *qmp) error {
		state, err := m.dataDiskRuntime(disk)
		if err != nil || state.attached {
			return err
		}
		if !state.descriptor {
			if file == nil {
				return ErrVMDataDiskConflict
			}
			if err := m.addFileToFDSet(file, disk.fdSet(), disk.opaque()); err != nil {
				return err
			}
		}
		if !state.node {
			if err := m.callWith("blockdev-add", json.RawMessage(block), nil); err != nil {
				return err
			}
		}
		return m.callWith("device_add", disk.deviceOptions(), nil)
	})
	if err != nil {
		return err
	}
	state, err = observeLiveDataDisk(ctx, socket, disk)
	if err == nil && !state.attached {
		return ErrVMDataDiskPending
	}
	return err
}

func observeLiveDataDisk(ctx context.Context, socket string, disk VMDataDisk) (liveDataDiskState, error) {
	var state liveDataDiskState
	err := withMonitor(ctx, socket, func(m *qmp) error {
		var err error
		state, err = m.dataDiskRuntime(disk)
		return err
	})
	return state, err
}

func (m *qmp) dataDiskRuntime(disk VMDataDisk, alternativeSizes ...uint64) (liveDataDiskState, error) {
	var state liveDataDiskState
	var runtime Status
	if err := m.call("query-status", &runtime); err != nil {
		return state, err
	}
	if !runtime.Running || runtime.State != "running" {
		return state, ErrVMDataDiskInactive
	}

	return m.dataDiskLayout(disk, alternativeSizes...)
}

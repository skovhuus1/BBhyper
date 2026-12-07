//go:build linux

package compute

import (
	"context"
	"encoding/json"
	"os"
)

type liveDataDiskState struct {
	descriptor bool
	node       bool
	attached   bool
}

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

func (m *qmp) dataDiskRuntime(disk VMDataDisk) (liveDataDiskState, error) {
	var state liveDataDiskState
	var runtime Status
	if err := m.call("query-status", &runtime); err != nil {
		return state, err
	}
	if !runtime.Running || runtime.State != "running" {
		return state, ErrVMDataDiskInactive
	}

	var devices []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := m.callWith("qom-list", map[string]string{"path": "/machine/peripheral"}, &devices); err != nil {
		return state, err
	}
	controller := false
	for _, device := range devices {
		switch device.Name {
		case vmDataSCSIController:
			controller = device.Type == vmDataSCSIControllerQOM
		case disk.deviceID():
			if device.Type != "child<scsi-hd>" {
				return state, ErrVMDataDiskConflict
			}
			state.attached = true
		}
	}
	if !controller {
		return state, ErrVMDataDiskUnsupported
	}

	fds, exists, err := m.fdSet(disk.fdSet())
	if err != nil {
		return state, err
	}
	if exists && (len(fds) != 1 || fds[0].Opaque != disk.opaque()) {
		return state, ErrVMDataDiskConflict
	}
	state.descriptor = exists

	var nodes []systemDiskMedium
	if err := m.call("query-named-block-nodes", &nodes); err != nil {
		return state, err
	}
	for _, node := range nodes {
		if node.Name != disk.nodeName() {
			continue
		}
		if !state.descriptor || node.File != disk.fdPath() || node.Driver != "qcow2" || node.ReadOnly ||
			node.Image.Format != "qcow2" || node.Image.VirtualSize != disk.SizeGiB<<30 ||
			node.BackingDepth != 0 || node.Encrypted || node.Image.BackingFilename != "" ||
			node.Image.FormatSpecific.Data.DataFile != "" || node.Image.FormatSpecific.Data.Corrupt {
			return state, ErrVMDataDiskConflict
		}
		state.node = true
	}
	return state, m.checkDataDiskDevice(disk, state)
}

func (m *qmp) checkDataDiskDevice(disk VMDataDisk, state liveDataDiskState) error {
	var blocks []blockDevice
	if err := m.call("query-block", &blocks); err != nil {
		return err
	}
	found := false
	for _, block := range blocks {
		if block.Inserted == nil || block.Inserted.Name != disk.nodeName() {
			continue
		}
		if found || block.QDev != disk.deviceID() || block.Removable || block.Inserted.ReadOnly {
			return ErrVMDataDiskConflict
		}
		found = true
	}
	if state.attached != found || state.attached && !state.node {
		return ErrVMDataDiskConflict
	}
	if !state.attached {
		return nil
	}

	path := "/machine/peripheral/" + disk.deviceID()
	var serial string
	if err := m.callWith("qom-get", map[string]string{"path": path, "property": "serial"}, &serial); err != nil {
		return err
	}
	if serial != disk.ID {
		return ErrVMDataDiskConflict
	}
	var scsiID uint8
	if err := m.callWith("qom-get", map[string]string{"path": path, "property": "scsi-id"}, &scsiID); err != nil {
		return err
	}
	if scsiID != disk.Slot {
		return ErrVMDataDiskConflict
	}
	return nil
}

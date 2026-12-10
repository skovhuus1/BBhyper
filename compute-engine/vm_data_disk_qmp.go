package compute

import (
	"slices"
	"strconv"
	"strings"
)

type liveDataDiskState struct {
	descriptor bool
	node       bool
	attached   bool
	medium     *systemDiskMedium
	block      *blockMedium
	fd         int
}

func (m *qmp) dataDiskLayout(disk VMDataDisk, alternativeSizes ...uint64) (liveDataDiskState, error) {
	var state liveDataDiskState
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

	attached, err := m.attachedDataDisk(disk)
	if err != nil {
		return state, err
	}
	if state.attached != (attached != nil) {
		return state, ErrVMDataDiskConflict
	}
	state.block = attached
	nodeName, diskPath, fdset := disk.nodeName(), disk.fdPath(), disk.fdSet()
	if attached != nil {
		movedPath := "/dev/fdset/" + strconv.Itoa(disk.mirrorFDSet())
		switch {
		case attached.Name == nodeName && attached.File == diskPath:
		case validDiskMirrorNode(attached.Name) && attached.File == diskPath:
			nodeName = attached.Name
		case validDiskMirrorNode(attached.Name) && attached.File == movedPath:
			nodeName, diskPath, fdset = attached.Name, movedPath, disk.mirrorFDSet()
		default:
			return state, ErrVMDataDiskConflict
		}
	}

	fds, exists, err := m.fdSet(fdset)
	if err != nil {
		return state, err
	}
	if exists && (len(fds) != 1 || fds[0].Opaque != disk.opaque()) {
		return state, ErrVMDataDiskConflict
	}
	state.descriptor = exists
	if exists {
		state.fd = fds[0].FD
	}

	var nodes []systemDiskMedium
	if err := m.call("query-named-block-nodes", &nodes); err != nil {
		return state, err
	}
	for _, node := range nodes {
		if node.Name != nodeName {
			continue
		}
		if state.node || !state.descriptor || node.File != diskPath || node.Driver != "qcow2" || node.ReadOnly ||
			node.Image.Format != "qcow2" || (node.Image.VirtualSize != disk.SizeGiB<<30 && !slices.Contains(alternativeSizes, node.Image.VirtualSize)) ||
			node.BackingDepth != 0 || node.Encrypted || node.Image.BackingFilename != "" ||
			node.Image.FormatSpecific.Data.DataFile != "" || node.Image.FormatSpecific.Data.Corrupt {
			return state, ErrVMDataDiskConflict
		}
		state.node = true
		state.medium = &node
	}
	if state.attached && !state.node {
		return state, ErrVMDataDiskConflict
	}
	return state, nil
}

func validDiskMirrorNode(name string) bool {
	suffix, ok := strings.CutPrefix(name, "move-")
	return ok && len(suffix) == 24 && strings.Trim(suffix, "0123456789abcdef") == ""
}

func (m *qmp) attachedDataDisk(disk VMDataDisk) (*blockMedium, error) {
	var blocks []blockDevice
	if err := m.call("query-block", &blocks); err != nil {
		return nil, err
	}
	path := "/machine/peripheral/" + disk.deviceID()
	var attached *blockMedium
	for _, block := range blocks {
		if block.QDev != disk.deviceID() && block.QDev != path {
			// A management node used by a different device is a conflict,
			// including during retries of an interrupted hotplug.
			if block.Inserted != nil && block.Inserted.Name == disk.nodeName() {
				return nil, ErrVMDataDiskConflict
			}
			continue
		}
		if attached != nil || block.Inserted == nil || block.Removable || block.Inserted.ReadOnly {
			return nil, ErrVMDataDiskConflict
		}
		attached = block.Inserted
	}
	if attached == nil {
		return nil, nil
	}

	var serial string
	if err := m.callWith("qom-get", map[string]string{"path": path, "property": "serial"}, &serial); err != nil {
		return nil, err
	}
	if serial != disk.ID {
		return nil, ErrVMDataDiskConflict
	}
	var scsiID uint8
	if err := m.callWith("qom-get", map[string]string{"path": path, "property": "scsi-id"}, &scsiID); err != nil {
		return nil, err
	}
	if scsiID != disk.Slot {
		return nil, ErrVMDataDiskConflict
	}
	return attached, nil
}

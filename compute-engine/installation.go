package compute

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

var ErrMediaLocked = errors.New("the guest has locked its installation drive")
var ErrMediaMismatch = errors.New("the live installation media differs from the VM definition")

const installationBlockNode = "cd0"
const externalISOFDSet = 1

var externalISODevicePath = "/dev/fdset/" + strconv.Itoa(externalISOFDSet)

type blockMedium struct {
	Name     string              `json:"node-name"`
	File     string              `json:"file"`
	ReadOnly bool                `json:"ro"`
	Bitmaps  []runtimeDiskBitmap `json:"dirty-bitmaps"`
	Image    struct {
		Format    string          `json:"format"`
		Size      uint64          `json:"virtual-size"`
		Backing   *struct{}       `json:"backing-image"`
		Snapshots []blockSnapshot `json:"snapshots"`
	} `json:"image"`
}

type blockSnapshot struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type blockDevice struct {
	QDev      string       `json:"qdev"`
	Removable bool         `json:"removable"`
	Locked    bool         `json:"locked"`
	Inserted  *blockMedium `json:"inserted"`
}

func isSystemDiskDevice(qdev string) bool {
	const path = "/machine/peripheral/" + systemDiskDevice
	return qdev == path || qdev == path+"/virtio-backend" || qdev == systemDiskDevice
}

// EjectInstallation detaches the read-only installation ISO without restarting the VM.
func EjectInstallation(ctx context.Context, d Definition) (Status, error) {
	if err := d.Validate(); err != nil {
		return Status{}, err
	}
	path, err := d.AttachedISO().path(MediaDir)
	if err != nil {
		return Status{}, err
	}
	socket := SocketPath(d.ID)
	if _, err := os.Lstat(socket); errors.Is(err, os.ErrNotExist) {
		// During systemd startup the process can have read its definition before opening QMP.
		output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "--property=ActiveState", "--value",
			"bbhyper-vm@"+d.ID+".service").Output()
		if err != nil {
			return Status{}, err
		}
		switch strings.TrimSpace(string(output)) {
		case "inactive", "failed":
			return Status{State: "stopped"}, nil
		default:
			return Status{}, errors.New("the VM is in transition and has no monitor")
		}
	} else if err != nil {
		return Status{}, err
	}
	return ejectISOWithReference(ctx, socket, path, d.ExternalISO.Revision)
}

func ejectISO(ctx context.Context, socket, expectedPath string) (Status, error) {
	return ejectISOWithReference(ctx, socket, expectedPath, "")
}

func ejectISOWithReference(ctx context.Context, socket, expectedPath, revision string) (Status, error) {
	var state Status
	err := withMonitor(ctx, socket, func(monitor *qmp) error {
		fdset := 0
		if revision != "" {
			var err error
			fdset, err = verifyExternalISOFD(monitor, revision)
			if err != nil {
				return err
			}
		}
		var devices []blockDevice
		if err := monitor.call("query-block", &devices); err != nil {
			return err
		}
		for _, device := range devices {
			if device.Inserted == nil || device.Inserted.Name != installationBlockNode {
				continue
			}
			if device.QDev == "" || !device.Removable || !device.Inserted.ReadOnly || device.Inserted.File != expectedPath ||
				(revision != "" && fdset == 0) {
				return ErrMediaMismatch
			}
			if device.Locked {
				return ErrMediaLocked
			}
			if err := monitor.callWith("eject", map[string]string{"id": device.QDev}, nil); err != nil {
				return err
			}
		}
		// The ISO's named node can outlive the tray. Release it too, including on retry.
		var nodes []blockMedium
		if err := monitor.call("query-named-block-nodes", &nodes); err != nil {
			return err
		}
		for _, node := range nodes {
			if node.Name != installationBlockNode {
				continue
			}
			if node.File != expectedPath || !node.ReadOnly || (revision != "" && fdset == 0) {
				return ErrMediaMismatch
			}
			if err := monitor.callWith("blockdev-del", map[string]string{"node-name": node.Name}, nil); err != nil {
				return err
			}
		}
		if fdset != 0 {
			current, err := verifyExternalISOFD(monitor, revision)
			if err != nil {
				return err
			}
			if current != 0 {
				if err := monitor.callWith("remove-fd", map[string]int{"fdset-id": current}, nil); err != nil {
					return err
				}
			}
		}
		if err := monitor.call("query-status", &state); err != nil {
			return err
		}
		if state.State == "" {
			return errors.New("QMP response did not contain VM state")
		}
		return nil
	})
	return state, err
}

func verifyExternalISOFD(monitor *qmp, revision string) (int, error) {
	fds, present, err := monitor.fdSet(externalISOFDSet)
	if err != nil {
		return 0, err
	}
	if !present {
		return 0, nil
	}
	if len(fds) != 1 || fds[0].Opaque != revision {
		return 0, ErrMediaMismatch
	}
	return externalISOFDSet, nil
}

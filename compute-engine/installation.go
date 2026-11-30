package compute

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
)

var ErrMediaLocked = errors.New("the guest has locked its installation drive")
var ErrMediaMismatch = errors.New("the live installation media differs from the VM definition")

const installationBlockNode = "cd0"

type blockMedium struct {
	Name     string `json:"node-name"`
	File     string `json:"file"`
	ReadOnly bool   `json:"ro"`
}

type blockDevice struct {
	QDev      string       `json:"qdev"`
	Removable bool         `json:"removable"`
	Locked    bool         `json:"locked"`
	Inserted  *blockMedium `json:"inserted"`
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
	return ejectISO(ctx, socket, path)
}

func ejectISO(ctx context.Context, socket, expectedPath string) (Status, error) {
	var state Status
	err := withMonitor(ctx, socket, func(monitor *qmp) error {
		var devices []blockDevice
		if err := monitor.call("query-block", &devices); err != nil {
			return err
		}
		for _, device := range devices {
			if device.Inserted == nil || device.Inserted.Name != installationBlockNode {
				continue
			}
			if device.QDev == "" || !device.Removable || !device.Inserted.ReadOnly || device.Inserted.File != expectedPath {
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
			if node.File != expectedPath || !node.ReadOnly {
				return ErrMediaMismatch
			}
			if err := monitor.callWith("blockdev-del", map[string]string{"node-name": node.Name}, nil); err != nil {
				return err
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

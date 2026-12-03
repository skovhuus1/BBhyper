//go:build linux

package cluster

import (
	"context"
	"fmt"
	"os/exec"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/host-os"
)

const haActivationTimer = "bbh-ha-activation.timer"

// EnableHostHAActivation installs the signed host units. It requires a working
// local quorum connection with access to the HA recovery state.
func EnableHostHAActivation(ctx context.Context, nodeID string) error {
	if _, err := ObserveLocalHAOutages(ctx, nodeID); err != nil {
		return err
	}
	const directory = "/etc/systemd/system"
	parent, err := openEnrollmentParent(directory)
	if err != nil {
		return err
	}
	defer unix.Close(parent)
	for _, unit := range []struct {
		name string
		data []byte
	}{
		{"bbh-ha-activation.service", hostos.HAActivationService},
		{haActivationTimer, hostos.HAActivationTimer},
	} {
		if err := publishQuorumFile(parent, directory, unit.name, unit.data, 0644); err != nil {
			return err
		}
	}
	activate, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--now", haActivationTimer}} {
		if output, err := exec.CommandContext(activate, "/usr/bin/systemctl", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("activate the HA VM retry timer: %w: %s", err, output)
		}
	}
	return nil
}

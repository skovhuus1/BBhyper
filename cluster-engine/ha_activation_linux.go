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

const (
	haActivationService = "bbh-ha-activation.service"
	haActivationTimer   = "bbh-ha-activation.timer"
	haFailoverService   = "bbh-ha-failover.service"
	haFailoverTimer     = "bbh-ha-failover.timer"
)

// EnableHostHAActivation installs the signed host units. It requires a working
// local quorum connection with access to the HA recovery state.
func EnableHostHAActivation(ctx context.Context, nodeID string) error {
	if _, err := ObserveLocalHAOutages(ctx, nodeID); err != nil {
		return err
	}
	return enableHATimer(ctx, haActivationService, hostos.HAActivationService, haActivationTimer, hostos.HAActivationTimer)
}

func EnableHostHAFailover(ctx context.Context, nodeID string) error {
	if _, err := ObserveLocalHAOutages(ctx, nodeID); err != nil {
		return err
	}
	return enableHATimer(ctx, haFailoverService, hostos.HAFailoverService, haFailoverTimer, hostos.HAFailoverTimer)
}

func enableHATimer(ctx context.Context, service string, serviceFile []byte, timer string, timerFile []byte) error {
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
		{service, serviceFile},
		{timer, timerFile},
	} {
		if err := publishQuorumFile(parent, directory, unit.name, unit.data, 0644); err != nil {
			return err
		}
	}
	activate, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--now", timer}} {
		if output, err := exec.CommandContext(activate, "/usr/bin/systemctl", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("activate %s: %w: %s", timer, err, output)
		}
	}
	return nil
}

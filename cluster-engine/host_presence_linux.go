//go:build linux

package cluster

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/host-os"
)

const (
	hostHeartbeatUnit       = "bbh-ha-heartbeat.service"
	hostHeartbeatCredential = "/run/credentials/" + hostHeartbeatUnit
	hostHeartbeatOwnership  = "/etc/bbhyper/ownership"
)

func RunHostHeartbeat(ctx context.Context) error {
	if os.Geteuid() == 0 || os.Getenv("CREDENTIALS_DIRECTORY") != hostHeartbeatCredential {
		return ErrHostPresenceAuthorization
	}
	root, err := os.OpenRoot(hostHeartbeatCredential)
	if err != nil {
		return err
	}
	defer root.Close()
	read := func(name string, maximum int64) ([]byte, error) {
		file, err := root.Open(name)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maximum {
			return nil, ErrHostPresenceAuthorization
		}
		data, err := io.ReadAll(io.LimitReader(file, maximum+1))
		if err != nil || int64(len(data)) > maximum {
			clear(data)
			return nil, ErrHostPresenceAuthorization
		}
		return data, nil
	}
	agentID, err := read("agent-id", 64)
	if err != nil {
		return err
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return err
	}
	node := NodeBoot{NodeID: strings.TrimSpace(string(agentID)), BootID: strings.TrimSpace(string(boot))}
	clusterID, connection, err := loadOwnershipCredentials("", read)
	if err != nil {
		return err
	}
	return publishHostPresence(ctx, connection, clusterID, node, hostPresenceTTL, hostPresenceTick)
}

func ObserveLocalHostPresence(ctx context.Context, nodeID string) (HostPresence, error) {
	if os.Geteuid() != 0 {
		return HostPresence{}, ErrHostPresenceAuthorization
	}
	clusterID, config, err := loadHostOwnership(hostHeartbeatOwnership, "")
	if err != nil {
		return HostPresence{}, err
	}
	return observeHostPresence(ctx, config, clusterID, nodeID)
}

func EnableHostHeartbeat(ctx context.Context, node NodeBoot) (HostPresence, error) {
	if os.Geteuid() != 0 || !node.valid() {
		return HostPresence{}, ErrHostPresenceAuthorization
	}
	if _, err := ObserveLocalHostPresence(ctx, node.NodeID); err != nil {
		return HostPresence{}, err
	}
	const directory = "/etc/systemd/system"
	parent, err := openEnrollmentParent(directory)
	if err != nil {
		return HostPresence{}, err
	}
	defer unix.Close(parent)
	if err := publishQuorumFile(parent, directory, hostHeartbeatUnit, hostos.HostHeartbeatService, 0644); err != nil {
		return HostPresence{}, err
	}
	activate, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--now", hostHeartbeatUnit}} {
		if output, err := exec.CommandContext(activate, "/usr/bin/systemctl", args...).CombinedOutput(); err != nil {
			return HostPresence{}, fmt.Errorf("activate the HA heartbeat service: %w: %s", err, output)
		}
	}
	wait, done := context.WithTimeout(ctx, 32*time.Second)
	defer done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var observed error
	for {
		presence, err := ObserveLocalHostPresence(wait, node.NodeID)
		if err == nil && presence.Present && presence.BootID == node.BootID {
			return presence, nil
		}
		observed = err
		select {
		case <-wait.Done():
			return HostPresence{}, errors.Join(errors.New("the local heartbeat was not confirmed by quorum"), observed)
		case <-ticker.C:
		}
	}
}

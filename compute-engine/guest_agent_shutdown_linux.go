//go:build linux

package compute

import (
	"context"
	"errors"
	"time"
)

// tryGuestAgentShutdown reports whether dispatch may have begun. The caller
// must observe the VM stop, since guest-shutdown is asynchronous.
func tryGuestAgentShutdown(ctx context.Context, vm Definition, monitor string) bool {
	if !vm.GuestAgentEnabled {
		return false
	}
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	retry := time.NewTicker(100 * time.Millisecond)
	defer retry.Stop()
	dispatchAttempted := false
	request := func(agent *guestAgent) error {
		var info struct {
			Commands []struct {
				Name    string `json:"name"`
				Enabled bool   `json:"enabled"`
			} `json:"supported_commands"`
		}
		if err := agent.call("guest-info", nil, &info); err != nil {
			return err
		}
		for _, command := range info.Commands {
			if command.Name != "guest-shutdown" || !command.Enabled {
				continue
			}
			if err := probe.Err(); err != nil {
				return err
			}
			if err := agent.connection.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
				return err
			}
			// A partial or interrupted write may have reached the guest.
			dispatchAttempted = true
			return agent.send("guest-shutdown", map[string]string{"mode": "powerdown"})
		}
		return nil
	}
	for {
		err := withManagedGuestAgent(probe, guestAgentSocket(monitor), request)
		if !errors.Is(err, errGuestAgentBusy) {
			return dispatchAttempted
		}
		select {
		case <-probe.Done():
			return false
		case <-retry.C:
		}
	}
}

package compute

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"time"
	"virtualization-platform/backup-engine"
)

type HealthPolicy struct {
	Check         backup.RestoreCheckSettings `json:"check"`
	OnHeartbeat   string                      `json:"onHeartbeat"`
	OnApplication string                      `json:"onApplication"`
	Failures      int                         `json:"failures"`
	Interval      int                         `json:"interval"`
}

type guestHealth struct {
	last, reported string
	count          int
}

func (h *guestHealth) observe(p HealthPolicy, state string, notify func(string, string) error) error {
	if h.last != state {
		h.count = 0
		h.last = state
	}
	h.count++
	if h.reported == state || state != "healthy" && h.count < p.Failures {
		return nil
	}
	action := ""
	switch state {
	case "heartbeat_lost":
		action = p.OnHeartbeat
	case "application_failed":
		action = p.OnApplication
	}
	if err := notify(state, action); err != nil {
		return err
	}
	h.reported = state
	return nil
}

func probeGuest(ctx context.Context, d Definition, p HealthPolicy, monitor string) (string, error) {
	report, err := readGuestAgent(ctx, d, monitor, false)
	if err != nil {
		return "", err
	}
	if report.State == GuestAgentUnresponsive {
		return "heartbeat_lost", nil
	}
	if report.State != GuestAgentResponsive {
		return "inactive", nil
	}
	child, stop := context.WithTimeout(ctx, time.Duration(p.Check.TimeoutSeconds)*time.Second)
	defer stop()
	err = withManagedGuestAgent(child, guestAgentSocket(monitor), func(c *guestAgent) error {
		return verifyRestoreApplication(child, c, p.Check.Application, p.Check.Arguments)
	})
	if err == nil {
		return "healthy", nil
	}
	report, err = readGuestAgent(ctx, d, monitor, false)
	if err != nil {
		return "", err
	}
	if report.State != GuestAgentResponsive {
		return "heartbeat_lost", nil
	}
	return "application_failed", nil
}

func WatchGuest(ctx context.Context, id string, data []byte) error {
	var p HealthPolicy
	if json.Unmarshal(data, &p) != nil || !p.Check.Valid() || p.Check.Application == "" || p.Failures < 1 || p.Failures > 100 || p.Interval < 1 || p.Interval > 3600 || !ValidID(id) {
		return fmt.Errorf("invalid guest health settings")
	}
	unit := regexp.MustCompile(`^bbh-health-[a-zA-Z0-9_-]+[.]service$`)
	for _, name := range []string{p.OnHeartbeat, p.OnApplication} {
		if name != "" && !unit.MatchString(name) {
			return fmt.Errorf("invalid response unit")
		}
	}
	h := guestHealth{}
	for ctx.Err() == nil {
		d, err := Load(DefinitionsDir, id)
		if err != nil {
			return err
		}
		if !d.GuestAgentEnabled {
			return fmt.Errorf("guest agent disabled")
		}
		state, err := probeGuest(ctx, d, p, SocketPath(d.ID))
		if err == nil {
			err = h.observe(p, state, func(event, action string) error {
				if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"vm": id, "event": event, "at": time.Now().UTC(), "action": action}); err != nil {
					return err
				}
				if action != "" {
					return exec.CommandContext(ctx, "systemctl", "start", "--no-block", action).Run()
				}
				return nil
			})
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second * time.Duration(p.Interval)):
		}
	}
	return nil
}

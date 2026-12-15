package compute

import (
	"context"
	"errors"
	"time"
)

func ManageDocker(ctx context.Context, vm Definition, r DockerRequest) (DockerResult, error) {
	var res DockerResult
	args := r.arguments()
	if args == nil || !vm.CloudInit.Docker || !vm.GuestAgentEnabled {
		return res, errors.New("not a managed Docker VM")
	}
	monitor := SocketPath(vm.ID)
	state, err := State(ctx, monitor)
	if err != nil || !state.Running || state.State != "running" {
		return res, errors.New("Docker VM not running")
	}
	return dockerViaAgent(ctx, guestAgentSocket(monitor), r)
}

func dockerViaAgent(ctx context.Context, socket string, r DockerRequest) (DockerResult, error) {
	var res DockerResult
	args := r.arguments()
	if args == nil {
		return res, errors.New("invalid Docker request")
	}
	err := withManagedGuestAgent(ctx, socket, func(a *guestAgent) error {
		var start struct{ PID int }
		if err := a.call("guest-exec", map[string]any{"path": "/usr/bin/docker", "arg": args, "capture-output": true}, &start); err != nil {
			return err
		}
		if start.PID <= 0 {
			return errors.New("invalid Docker process")
		}
		tick := time.NewTicker(300 * time.Millisecond)
		defer tick.Stop()
		for {
			var s struct {
				Exited bool
				Code   *int   `json:"exitcode"`
				Out    []byte `json:"out-data"`
				Err    []byte `json:"err-data"`
				OutCut bool   `json:"out-truncated"`
				ErrCut bool   `json:"err-truncated"`
			}
			if err := a.call("guest-exec-status", map[string]int{"pid": start.PID}, &s); err != nil {
				return err
			}
			if s.Exited {
				res = r.parse(s.Out, s.Err, s.Code == nil || *s.Code != 0, s.OutCut || s.ErrCut)
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-tick.C:
			}
		}
	})
	return res, err
}

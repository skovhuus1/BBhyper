package container

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"virtualization-platform/compute-engine"
)

type receipt struct {
	ID      string  `json:"id"`
	Request Request `json:"request"`
	Result  *Result `json:"result,omitempty"`
}

func Apply(ctx context.Context, id, operation string, input Request) (Result, error) {
	return apply(ctx, id, operation, input, nil)
}

func apply(ctx context.Context, id, operation string, input Request, targetPrivilege *bool) (Result, error) {
	if !input.Valid(id) || !compute.ValidID(operation) || (input.Action.Provisions() && operation != id) {
		return Result{}, ErrInvalid
	}
	if !Available() {
		return Result{}, ErrUnavailable
	}
	var result Result
	err := compute.WithDefinitionLock(ctx, Root, true, func() error {
		requests := filepath.Join(Root, ".operations")
		if err := os.Mkdir(requests, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := trustedDirectory(requests); err != nil {
			return err
		}
		if err := compute.SyncDefinitions(Root); err != nil {
			return err
		}
		path := filepath.Join(requests, operation+".json")
		latest := filepath.Join(requests, id+".latest")
		r := receipt{ID: id, Request: input}
		existing := readRecord(path, &r)
		switch {
		case errors.Is(existing, os.ErrNotExist):
			if err := verifyTargetPrivilege(id, input.Action, targetPrivilege, false); err != nil {
				return err
			}
			// A later command supersedes any previous unconfirmed transition.
			if err := writeRecord(latest, operation); err != nil {
				return err
			}
			if err := writeRecord(path, r); err != nil {
				return err
			}
		case existing != nil:
			return existing
		case r.ID != id || r.Request != input:
			return ErrConflict
		case r.Result != nil:
			result = *r.Result
			return nil
		default:
			var owner string
			if err := readRecord(latest, &owner); err != nil {
				return err
			}
			if owner != operation {
				return ErrConflict
			}
			if err := verifyTargetPrivilege(id, input.Action, targetPrivilege, true); err != nil {
				return err
			}
		}
		var err error
		switch input.Action {
		case Create, Clone:
			result, err = provision(ctx, id, input)
		case Delete:
			result, err = retire(ctx, id, operation, input.Name)
		default:
			result, err = changePower(ctx, id, input.Action)
		}
		if err != nil {
			return err
		}
		r.Result = &result
		return writeRecord(path, r)
	})
	return result, err
}

func verifyTargetPrivilege(id string, action Action, expected *bool, replay bool) error {
	if expected == nil || action.Provisions() {
		return nil
	}
	definition, err := load(id)
	if replay && action == Delete && errors.Is(err, ErrNotFound) {
		return nil // Retirement still requires the original durable operation ID.
	}
	if err != nil {
		return err
	}
	if definition.Privileged != *expected {
		return ErrPrivilege
	}
	return nil
}

func List(ctx context.Context) ([]Status, error) {
	result := make([]Status, 0)
	existing, err := definitions()
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	for _, d := range existing {
		observed, err := runtimeState(ctx, d.ID)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			observed = "unknown"
		}
		result = append(result, Status{Definition: d, State: observed})
	}
	return result, nil
}

func CheckStart(id string) error {
	if !Available() {
		return ErrUnavailable
	}
	if retired, err := checkRetired(id); err != nil {
		return err
	} else if retired {
		return ErrNotFound
	}
	d, err := load(id)
	if err != nil {
		return err
	}
	return checkConfiguration(d)
}

func checkRetired(id string) (bool, error) {
	if !compute.ValidID(id) {
		return false, ErrInvalid
	}
	_, err := os.Lstat(filepath.Join(Root, ".retired-"+id))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func runtimeState(ctx context.Context, id string) (string, error) {
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(probe, "/usr/bin/lxc-info", "-P", Root, "-n", id, "-sH").Output()
	if err != nil {
		return "", err
	}
	switch strings.TrimSpace(string(output)) {
	case "STOPPED":
		return "stopped", nil
	case "RUNNING":
		return "running", nil
	case "FROZEN":
		return "suspended", nil
	default:
		return "unknown", nil
	}
}

func changePower(ctx context.Context, id string, action Action) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 52*time.Second)
	defer cancel()
	if err := CheckStart(id); err != nil {
		return Result{}, err
	}
	current, err := runtimeState(ctx, id)
	if err != nil {
		return Result{}, err
	}
	unit := "bbhyper-container@" + id + ".service"
	var target string
	switch action {
	case Start:
		target = "running"
		if current != "stopped" && current != target {
			return Result{}, ErrState
		}
		if current != target {
			err = run(ctx, "/usr/bin/systemctl", "start", unit)
		}
	case Stop:
		target = "stopped"
		if current == "suspended" {
			if err := run(ctx, "/usr/bin/lxc-unfreeze", "-P", Root, "-n", id); err != nil {
				return Result{}, err
			}
		}
		err = run(ctx, "/usr/bin/systemctl", "stop", unit)
	case Freeze:
		target = "suspended"
		if current != "running" && current != target {
			return Result{}, ErrState
		}
		if current != target {
			err = run(ctx, "/usr/bin/lxc-freeze", "-P", Root, "-n", id)
		}
	case Thaw:
		target = "running"
		if current != "suspended" && current != target {
			return Result{}, ErrState
		}
		if current != target {
			err = run(ctx, "/usr/bin/lxc-unfreeze", "-P", Root, "-n", id)
		}
	}
	if err != nil {
		return Result{}, err
	}
	deadline, stopProbe := context.WithTimeout(ctx, 10*time.Second)
	defer stopProbe()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		if state, err := runtimeState(deadline, id); err == nil && state == target {
			return Result{ID: id, State: target}, nil
		}
		select {
		case <-deadline.Done():
			return Result{}, ErrUnknown
		case <-ticker.C:
		}
	}
}

func retire(ctx context.Context, id, operation, name string) (Result, error) {
	var result Result
	err := withOfflineLock(filepath.Join(Root, ".runtime-"+id), func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		retiredPath := filepath.Join(Root, ".retired-"+id)
		var original string
		retired := readRecord(retiredPath, &original)
		if retired != nil && !errors.Is(retired, os.ErrNotExist) {
			return retired
		}
		if retired == nil && original != operation {
			return ErrNotFound
		}
		live, removal := filepath.Join(Root, id), filepath.Join(Root, ".removing-"+id)
		d, err := load(id)
		switch {
		case err == nil:
			if d.Name != name {
				return ErrName
			}
			state, err := runtimeState(ctx, id)
			if err != nil || state != "stopped" {
				return ErrState
			}
			if err := noMounts(live); err != nil {
				return err
			}
			if retired != nil {
				if err := writeRecord(retiredPath, operation); err != nil {
					return err
				}
			}
			if err := os.Rename(live, removal); err != nil {
				return err
			}
			if err := compute.SyncDefinitions(Root); err != nil {
				return err
			}
		case retired == nil && errors.Is(err, ErrNotFound):
		default:
			return err
		}
		if err := removeTree(removal); err != nil {
			return err
		}
		if err := compute.SyncDefinitions(Root); err != nil {
			return err
		}
		result = Result{ID: id, State: "removed"}
		return nil
	})
	return result, err
}

func run(ctx context.Context, binary string, args ...string) error {
	cmd := taskCommand(ctx, binary, args...)
	if _, err := cmd.Output(); err != nil {
		return commandError(binary, err)
	}
	return nil
}

func commandError(binary string, err error) error {
	var failure *exec.ExitError
	if errors.As(err, &failure) && len(failure.Stderr) > 0 {
		return fmt.Errorf("%s: %w: %s", filepath.Base(binary), err, strings.TrimSpace(string(failure.Stderr[:min(len(failure.Stderr), 400)])))
	}
	return fmt.Errorf("%s: %w", filepath.Base(binary), err)
}

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"virtualization-platform/compute-engine"
)

func runVMShutdownPlan(ctx context.Context, args []string) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "--host-shutdown" {
		return errors.New("vm-shutdown-plan takes no arguments or --host-shutdown")
	}
	if len(args) == 1 {
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		status, _ := exec.CommandContext(probe, "/usr/bin/systemctl", "is-system-running").Output()
		cancel()
		if strings.TrimSpace(string(status)) != "stopping" {
			return nil
		}
	}
	var definitions []compute.Definition
	err := compute.WithDefinitionLock(ctx, compute.DefinitionsDir, false, func() error {
		var err error
		definitions, err = compute.List(compute.DefinitionsDir)
		return err
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return shutdownVMsInOrder(ctx, definitions, func(ctx context.Context, id string) error {
		state, err := compute.PowerState(ctx, id)
		if err != nil {
			return err
		}
		if state == "stopped" || state == "failed" {
			return nil
		}
		if _, err := compute.ChangePower(ctx, id, compute.PowerShutdown); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "VM shutdown plan confirmed %s stopped\n", id)
		return nil
	})
}

func shutdownVMsInOrder(ctx context.Context, definitions []compute.Definition, stop func(context.Context, string) error) error {
	policies := make(map[string]compute.VMStartPolicy, len(definitions))
	var dependents []string
	for _, vm := range definitions {
		policies[vm.ID] = vm.StartPolicy
		if vm.StartPolicy.Dependencies != "" {
			dependents = append(dependents, vm.ID)
		}
	}
	order, err := compute.VMDependencyOrder(dependents, func(id string) (compute.VMStartPolicy, error) {
		// A VM removed from this host is outside its shutdown plan.
		return policies[id], nil
	})
	if err != nil {
		return err
	}
	slices.Reverse(order)
	blocked := make(map[string]bool)
	var result error
	for _, id := range order {
		if err := ctx.Err(); err != nil {
			return errors.Join(result, err)
		}
		policy, present := policies[id]
		if !present {
			continue
		}
		if !blocked[id] {
			if err := stop(ctx, id); err == nil {
				continue
			} else {
				result = errors.Join(result, fmt.Errorf("VM %s: %w", id, err))
			}
		}
		for _, dependency := range policy.Dependencies.IDs() {
			blocked[dependency] = true
		}
	}
	return result
}

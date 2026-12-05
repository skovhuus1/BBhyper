package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/compute-engine"
)

const vmAutostartRun = "/run/bbhyper-vm-autostart"

type vmAutostartPlan struct {
	VMs       []vmAutostartItem `json:"vms"`
	ReadyNano int64             `json:"readyNano"`
}

type vmAutostartItem struct {
	ID           string `json:"id"`
	DelaySeconds uint16 `json:"delaySeconds"`
}

func runVMAutostart(ctx context.Context, args []string) error {
	switch len(args) {
	case 0:
		plan, err := loadVMAutostartPlan(ctx, compute.DefinitionsDir, vmAutostartRun)
		if err != nil {
			return err
		}
		now, err := bootNanoseconds()
		if err != nil {
			return err
		}
		var result error
		started := time.Now()
		for _, item := range plan.VMs {
			if seen, err := vmStartRecorded(vmAutostartRun, item.ID); err != nil || seen {
				result = errors.Join(result, err)
				continue
			}
			delay := max(time.Microsecond, time.Duration(plan.ReadyNano-now)+time.Duration(item.DelaySeconds)*time.Second-time.Since(started))
			if err := scheduleVMAutostart(ctx, item.ID, delay, "/usr/lib/bbhyper/bbhyper-compute", "vm-autostart", item.ID); err != nil {
				result = errors.Join(result, err)
			}
		}
		return result
	case 1:
		return startPlannedVM(ctx, compute.DefinitionsDir, vmAutostartRun, args[0], compute.Start)
	default:
		return errors.New("provide at most one VM identifier to vm-autostart")
	}
}

func bootNanoseconds() (int64, error) {
	var stamp unix.Timespec
	err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &stamp)
	return stamp.Nano(), err
}

func loadVMAutostartPlan(ctx context.Context, definitions, directory string) (plan vmAutostartPlan, err error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return vmAutostartPlan{}, err
	}
	if err := os.MkdirAll(definitions, 0755); err != nil {
		return vmAutostartPlan{}, err
	}
	err = compute.WithDefinitionLock(ctx, definitions, true, func() error {
		path := filepath.Join(directory, "plan.json")
		data, err := os.ReadFile(path)
		if err == nil {
			if err := json.Unmarshal(data, &plan); err != nil {
				return err
			}
			if plan.ReadyNano < 0 {
				return errors.New("invalid VM host-start plan timestamp")
			}
			for _, item := range plan.VMs {
				if !compute.ValidID(item.ID) || item.DelaySeconds > compute.MaxVMStartDelaySeconds {
					return errors.New("invalid VM host-start plan")
				}
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		entries, err := os.ReadDir(definitions)
		if err != nil {
			return err
		}
		plan.ReadyNano, err = bootNanoseconds()
		if err != nil {
			return err
		}
		for _, entry := range entries {
			id, ok := strings.CutSuffix(entry.Name(), ".json")
			if !ok || !compute.ValidID(id) {
				continue
			}
			vm, err := compute.Load(definitions, id)
			if err != nil {
				fmt.Fprintf(os.Stderr, "VM host-start plan skipped %s: %v\n", id, err)
				continue
			}
			if vm.StartPolicy.Autostart {
				plan.VMs = append(plan.VMs, vmAutostartItem{ID: id, DelaySeconds: vm.StartPolicy.DelaySeconds})
			}
		}
		file, err := os.CreateTemp(directory, ".plan-*")
		if err != nil {
			return err
		}
		defer os.Remove(file.Name())
		err = json.NewEncoder(file).Encode(plan)
		if err := errors.Join(err, file.Close()); err != nil {
			return err
		}
		return os.Rename(file.Name(), path)
	})
	return plan, err
}

func scheduleVMAutostart(ctx context.Context, id string, delay time.Duration, command ...string) error {
	unit := "bbhyper-vm-autostart-" + id
	interval := fmt.Sprintf("%dus", delay.Microseconds())
	run, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := []string{"--quiet", "--collect",
		"--unit=" + unit, "--on-active=" + interval, "--timer-property=AccuracySec=250ms",
		"--property=Type=oneshot", "--property=TimeoutStartSec=90s"}
	output, err := exec.CommandContext(run, "/usr/bin/systemd-run", append(args, command...)...).CombinedOutput()
	if err == nil {
		return nil
	}
	if exec.CommandContext(run, "/usr/bin/systemctl", "is-active", "--quiet", unit+".timer").Run() == nil {
		return nil
	}
	return fmt.Errorf("schedule host startup for VM %s: %s: %w", id, strings.TrimSpace(string(output)), err)
}

func startPlannedVM(ctx context.Context, definitions, directory, id string, start func(context.Context, string) error) error {
	if !compute.ValidID(id) {
		return errors.New("invalid VM identifier")
	}
	return compute.WithDefinitionLock(ctx, definitions, false, func() error {
		vm, err := compute.Load(definitions, id)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || !vm.StartPolicy.Autostart {
			return err
		}
		claimed, err := recordVMStart(directory, id)
		if err != nil || !claimed {
			return err
		}
		return start(ctx, id)
	})
}

func vmStartRecorded(directory, id string) (bool, error) {
	_, err := os.Stat(filepath.Join(directory, id))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func recordVMStart(directory, id string) (bool, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return false, err
	}
	file, err := os.OpenFile(filepath.Join(directory, id), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, file.Close()
}

func recordHostVMStart(id string) {
	if _, err := recordVMStart(vmAutostartRun, id); err != nil {
		fmt.Fprintf(os.Stderr, "record VM power-on for host startup: %v\n", err)
	}
}

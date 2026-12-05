package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"virtualization-platform/compute-engine"
)

func TestVMAutostartRetainsBootPlanAndHonorsCancellation(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	ctx := t.Context()
	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Auto VM",
		VCPUs: 1, MemoryMiB: 256, DiskGiB: 1, StartPolicy: compute.VMStartPolicy{Autostart: true, DelaySeconds: 30}}
	disabled := vm
	disabled.ID, disabled.StartPolicy = compute.NewID(), compute.VMStartPolicy{}
	if err := compute.Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	if err := compute.Save(dir, disabled); err != nil {
		t.Fatal(err)
	}
	plan, err := loadVMAutostartPlan(ctx, dir, state)
	if err != nil || len(plan.VMs) != 1 || plan.VMs[0] != (vmAutostartItem{ID: vm.ID, DelaySeconds: 30}) {
		t.Fatalf("unexpected host-start plan: %+v, %v", plan, err)
	}
	vm.StartPolicy.Autostart, disabled.StartPolicy.Autostart = false, true
	if err := compute.CommitEdit(dir, vm); err != nil {
		t.Fatal(err)
	}
	if err := compute.CommitEdit(dir, disabled); err != nil {
		t.Fatal(err)
	}
	afterRestart, err := loadVMAutostartPlan(ctx, dir, state)
	if err != nil || !reflect.DeepEqual(plan, afterRestart) {
		t.Fatalf("restarting the agent changed the boot plan: %+v, %v", afterRestart, err)
	}
	count := 0
	start := func(context.Context, string) error { count++; return nil }
	if err := startPlannedVM(ctx, dir, state, vm.ID, vmDependencyWait, vmRunning, start); err != nil || count != 0 {
		t.Fatalf("a cancelled timer still started the guest: %v", err)
	}
	vm.StartPolicy.Autostart = true
	if err := compute.CommitEdit(dir, vm); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := startPlannedVM(ctx, dir, state, vm.ID, vmDependencyWait, vmRunning, start); err != nil {
			t.Fatal(err)
		}
	}
	if count != 1 {
		t.Fatalf("automatic power-on was applied %d times", count)
	}
	if _, err := recordVMStart(state, disabled.ID); err != nil {
		t.Fatal(err)
	}
	if err := startPlannedVM(ctx, dir, state, disabled.ID, vmDependencyWait, vmRunning, start); err != nil || count != 1 {
		t.Fatalf("a previously started VM was restarted automatically: %v", err)
	}
}

func TestNativeVMAutostartTimer(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_VM_AUTOSTART") != "1" {
		t.Skip("requires a disposable systemd host")
	}
	ctx := t.Context()
	id := compute.NewID()
	marker := filepath.Join(t.TempDir(), "started")
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = exec.CommandContext(stop, "systemctl", "stop", "bbhyper-vm-autostart-"+id+".timer",
			"bbhyper-vm-autostart-"+id+".service").Run()
	})
	began := time.Now()
	if err := scheduleVMAutostart(ctx, id, 2*time.Second, "/usr/bin/touch", marker); err != nil {
		t.Fatal(err)
	}
	if err := scheduleVMAutostart(ctx, id, 10*time.Second, "/usr/bin/touch", marker); err != nil {
		t.Fatalf("resuming the existing plan should reuse the timer: %v", err)
	}
	for time.Since(began) < 7*time.Second {
		if _, err := os.Stat(marker); err == nil {
			if elapsed := time.Since(began); elapsed < 1800*time.Millisecond {
				t.Fatalf("systemd ignored the start delay: %s", elapsed)
			}
			return
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the delayed systemd service did not run")
}

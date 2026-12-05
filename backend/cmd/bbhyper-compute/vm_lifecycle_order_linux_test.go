package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"virtualization-platform/compute-engine"
)

func TestOrderedVMStartupAndShutdown(t *testing.T) {
	dir, attempts := t.TempDir(), t.TempDir()
	ctx := t.Context()
	provider := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Provider",
		VCPUs: 1, MemoryMiB: 256, DiskGiB: 1, StartPolicy: compute.VMStartPolicy{Autostart: true, DelaySeconds: 30}}
	middle, client := provider, provider
	middle.ID, middle.Name, middle.StartPolicy.DelaySeconds = compute.NewID(), "Middleware", 1
	client.ID, client.Name, client.StartPolicy.DelaySeconds = compute.NewID(), "Client", 0
	middle.StartPolicy.Dependencies = compute.VMStartDependencies(provider.ID)
	client.StartPolicy.Dependencies = compute.VMStartDependencies(middle.ID)
	definitions := []compute.Definition{client, middle, provider}
	for _, vm := range definitions {
		if err := compute.Save(dir, vm); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := loadVMAutostartPlan(ctx, dir, attempts)
	if err != nil || len(plan.VMs) != 3 {
		t.Fatalf("boot plan: %+v, %v", plan, err)
	}
	for _, vm := range plan.VMs {
		if vm.DelaySeconds != 30 {
			t.Fatalf("VM %s did not wait for the provider's delay: %d", vm.ID, vm.DelaySeconds)
		}
	}

	var sequence []string
	var lock sync.Mutex
	active := make(map[string]bool)
	running := func(_ context.Context, id string) bool {
		lock.Lock()
		defer lock.Unlock()
		return active[id]
	}
	start := func(_ context.Context, id string) error {
		lock.Lock()
		defer lock.Unlock()
		active[id] = true
		sequence = append(sequence, id)
		return nil
	}
	// With the root unavailable, the dependent must time out without starting.
	timedOut := t.TempDir()
	if err := startPlannedVM(ctx, dir, timedOut, middle.ID, time.Millisecond, running, start); err == nil ||
		!strings.Contains(err.Error(), provider.ID) || len(sequence) != 0 {
		t.Fatalf("blocked dependency: started %v, %v", sequence, err)
	}
	active[provider.ID] = true
	if err := startPlannedVM(ctx, dir, timedOut, middle.ID, time.Second, running, start); err != nil || len(sequence) != 0 {
		t.Fatalf("expired boot attempt resumed within the same boot: %+v, %v", sequence, err)
	}
	clear(active)
	errorsCh := make(chan error, 2)
	for _, id := range []string{client.ID, middle.ID} {
		go func() { errorsCh <- startPlannedVM(ctx, dir, attempts, id, 5*time.Second, running, start) }()
	}
	if err := startPlannedVM(ctx, dir, attempts, provider.ID, time.Second, running, start); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-errorsCh; err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{provider.ID, middle.ID, client.ID}; !reflect.DeepEqual(sequence, want) {
		t.Fatalf("startup sequence: got %v, want %v", sequence, want)
	}

	sequence = nil
	stop := func(_ context.Context, id string) error { sequence = append(sequence, id); return nil }
	if err := shutdownVMsInOrder(ctx, definitions, stop); err != nil {
		t.Fatal(err)
	}
	if want := []string{client.ID, middle.ID, provider.ID}; !reflect.DeepEqual(sequence, want) {
		t.Fatalf("shutdown sequence: got %v, want %v", sequence, want)
	}
	sequence = nil
	stop = func(_ context.Context, id string) error {
		sequence = append(sequence, id)
		return compute.ErrShutdownTimeout
	}
	if err := shutdownVMsInOrder(ctx, definitions, stop); !errors.Is(err, compute.ErrShutdownTimeout) ||
		!reflect.DeepEqual(sequence, []string{client.ID}) {
		t.Fatalf("providers were shut down under an active dependent: %v, %v", sequence, err)
	}
	provider.StartPolicy.Dependencies = compute.VMStartDependencies(client.ID)
	sequence = nil
	if err := shutdownVMsInOrder(ctx, []compute.Definition{provider, middle, client}, stop); !errors.Is(err, compute.ErrVMDependencyCycle) || len(sequence) != 0 {
		t.Fatalf("shutdown followed a cyclic plan: %v, %v", sequence, err)
	}
}

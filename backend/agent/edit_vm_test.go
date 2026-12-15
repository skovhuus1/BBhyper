package agent

import (
	"context"
	"errors"
	"net/netip"
	"runtime"
	"strings"
	"testing"

	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

func TestVMDataDiskEditResumesTheReservedSlot(t *testing.T) {
	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Data disk guest",
		VCPUs: 2, MemoryMiB: 1024, DataDiskController: true}
	vm.DataDisks[0] = compute.VMDataDisk{ID: compute.NewID(), Slot: 1, SizeGiB: 4}
	input := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{Revision: vm.Revision(), DataDiskGiB: new(uint64(16))}}
	invalid := input.VMEdit
	invalid.DataDiskController = new(true)
	if !input.Valid(vm.ID) || invalid.Valid(vm.ID) {
		t.Fatal("data disk changes must be submitted individually")
	}
	state := func(context.Context, string) (string, error) { return "running", nil }
	var reserved compute.VMDataDisk
	_, err := editVMDataDisk(t.Context(), vm, input, state,
		func(_ context.Context, next compute.Definition, disk compute.VMDataDisk, _ string) (compute.Definition, error) {
			reserved = disk
			next.DataDisks[1] = disk
			vm = next
			return next, compute.ErrVMDataDiskPending
		})
	if !errors.Is(err, VMError{Code: "vm_data_disk_pending"}) ||
		reserved != (compute.VMDataDisk{ID: input.OperationID, Slot: 2, SizeGiB: 16}) {
		t.Fatalf("reservation = %+v, error = %v", reserved, err)
	}
	finish := func(_ context.Context, next compute.Definition, disk compute.VMDataDisk, _ string) (compute.Definition, error) {
		if disk != reserved {
			t.Fatalf("retry selected a different disk: %+v", disk)
		}
		return next, nil
	}
	result, err := editVMDataDisk(t.Context(), vm, input, state, finish)
	if err != nil || result.Revision != vm.Revision() {
		t.Fatalf("resume = %+v, error = %v", result, err)
	}
	conflict := input
	conflict.DataDiskGiB = new(uint64(24))
	if _, err := planLocalVMDataDisk(vm, conflict); !errors.Is(err, VMError{Code: "vm_edit_conflict"}) {
		t.Fatalf("mismatched retry returned %v", err)
	}
	stale := input
	stale.OperationID = compute.NewID()
	if _, err := planLocalVMDataDisk(vm, stale); !errors.Is(err, VMError{Code: "vm_revision_changed"}) {
		t.Fatalf("new operation at stale revision returned %v", err)
	}
}

func TestVMDataDiskConnectionEditRevision(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires the Linux disk configuration path")
	}
	dir := t.TempDir()
	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Data disk guest",
		VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, DataDiskController: true}
	disk := compute.VMDataDisk{ID: compute.NewID(), Slot: 1, SizeGiB: 4}
	vm.DataDisks[0] = disk
	if err := compute.Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	input := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{Revision: vm.Revision(),
		DataDiskConnection: &VMDataDiskConnectionEdit{DiskID: disk.ID, Action: "disconnect"}}}
	if !input.Valid(vm.ID) {
		t.Fatal("the dedicated connection edit was rejected")
	}
	invalid := input
	invalid.DataDiskGiB = new(uint64(4))
	if invalid.Valid(vm.ID) {
		t.Fatal("the connection edit accepted a second change")
	}
	active := func(context.Context, string) (string, error) { return "running", nil }
	if _, err := editVMDefinition(t.Context(), dir, vm.ID, input, active, nil); !errors.Is(err, VMError{Code: "vm_edit_active"}) {
		t.Fatalf("connection edit on a running VM returned %v", err)
	}
	stopped := func(context.Context, string) (string, error) { return "stopped", nil }
	result, err := editVMDefinition(t.Context(), dir, vm.ID, input, stopped, nil)
	if err != nil || result.Revision == input.Revision {
		t.Fatalf("disconnect failed: %+v, %v", result, err)
	}
	replayed, err := editVMDefinition(t.Context(), dir, vm.ID, input, active, nil)
	if err != nil || replayed != result {
		t.Fatalf("retry after start did not receive the confirmed result: %+v, %v", replayed, err)
	}
	input.DataDiskConnection = &VMDataDiskConnectionEdit{DiskID: disk.ID, Action: "connect"}
	if _, err := editVMDefinition(t.Context(), dir, vm.ID, input, stopped, nil); !errors.Is(err, VMError{Code: "vm_edit_conflict"}) {
		t.Fatalf("changing a saved request returned %v", err)
	}
	input.OperationID = compute.NewID()
	if _, err := editVMDefinition(t.Context(), dir, vm.ID, input, stopped, nil); !errors.Is(err, VMError{Code: "vm_revision_changed"}) {
		t.Fatalf("a fresh request with a stale revision returned %v", err)
	}
}

func TestEditVMStartDependenciesRejectsCyclesAndMissingGuests(t *testing.T) {
	dir := t.TempDir()
	provider := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Gateway",
		VCPUs: 1, MemoryMiB: 384, DiskGiB: 1}
	client := provider
	client.ID, client.Name = compute.NewID(), "Application"
	client.StartPolicy = compute.VMStartPolicy{Autostart: true, Dependencies: compute.VMStartDependencies(provider.ID)}
	for _, vm := range []compute.Definition{provider, client} {
		if err := compute.Save(dir, vm); err != nil {
			t.Fatal(err)
		}
	}
	state := func(context.Context, string) (string, error) { return "stopped", nil }
	check := func(context.Context, compute.Definition) error { return nil }
	for _, item := range []struct{ dependency, code string }{
		{client.ID, "vm_start_dependency_cycle"},
		{compute.NewID(), "vm_start_dependency_unavailable"},
	} {
		input := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
			Revision: provider.Revision(), Name: provider.Name, VCPUs: provider.VCPUs, MemoryMiB: provider.MemoryMiB,
			StartPolicy: &VMStartPolicyEdit{Autostart: true, Dependencies: new(compute.VMStartDependencies(item.dependency))},
		}}
		if _, err := editVMDefinition(t.Context(), dir, provider.ID, input, state, check); err != (VMError{item.code}) {
			t.Fatalf("want %s, got %v", item.code, err)
		}
	}
	if saved, err := compute.Load(dir, provider.ID); err != nil || saved != provider {
		t.Fatalf("rejected policy changed the provider: %+v, %v", saved, err)
	}
	input := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
		Revision: client.Revision(), Name: client.Name, VCPUs: client.VCPUs, MemoryMiB: client.MemoryMiB,
		StartPolicy: &VMStartPolicyEdit{DelaySeconds: 12},
	}}
	updated, err := editVMDefinition(t.Context(), dir, client.ID, input, state, check)
	if err != nil {
		t.Fatal(err)
	}
	if saved, err := compute.Load(dir, client.ID); err != nil || saved.StartPolicy.Autostart ||
		saved.StartPolicy.DelaySeconds != 12 || saved.StartPolicy.Dependencies != client.StartPolicy.Dependencies {
		t.Fatalf("older edit did not preserve the dependency: %+v, %v", saved, err)
	}
	input.OperationID, input.Revision = compute.NewID(), updated.Revision
	input.StartPolicy.Dependencies = new(compute.VMStartDependencies)
	first, err := editVMDefinition(t.Context(), dir, client.ID, input, state, check)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := editVMDefinition(t.Context(), dir, client.ID, input, state, check); err != nil || replay != first {
		t.Fatalf("dependency removal cannot be replayed: %+v, %v", replay, err)
	}
	if saved, err := compute.Load(dir, client.ID); err != nil || saved.StartPolicy.Dependencies != "" {
		t.Fatalf("cleared dependencies were not saved: %+v, %v", saved, err)
	}
}

func TestNetworkVMEditPermitsOnlyItsOwnChange(t *testing.T) {
	id := compute.NewID()
	revision := strings.Repeat("a", 64)
	for _, input := range []VMEdit{
		{Revision: revision, NetworkRateOnly: true, NetworkEgressKBps: new(uint32(200))},
		{Revision: revision, NetworkPolicyOnly: true, GuestPolicy: new(network.GuestPolicy)},
		{Revision: revision, AdditionalNetworkAdapters: new(compute.VMAdditionalNetworkAdapters)},
	} {
		if !input.Valid(id) {
			t.Fatalf("rejected a dedicated network edit: %+v", input)
		}
		input.CPUTopology = &compute.CPUTopology{Sockets: 1, Cores: 1, Threads: 1}
		if input.Valid(id) {
			t.Fatalf("accepted a CPU edit through network-only permissions: %+v", input)
		}
		input.CPUTopology = nil
		input.CPUPolicy = &compute.CPUPolicy{Weight: 100}
		if input.Valid(id) {
			t.Fatalf("accepted a resource policy through network-only permissions: %+v", input)
		}
		input.CPUPolicy = nil
		input.NICModel = new(compute.NICRTL8139)
		if input.Valid(id) {
			t.Fatalf("accepted an adapter model through network-only permissions: %+v", input)
		}
		input.NICModel = nil
		input.StartPolicy = &VMStartPolicyEdit{Autostart: true, DelaySeconds: 20}
		if input.Valid(id) {
			t.Fatalf("accepted VM autostart through network-only permissions: %+v", input)
		}
		input.StartPolicy = nil
		input.NestedVirtualization = new(true)
		if input.Valid(id) {
			t.Fatalf("accepted nested virtualization through network-only permissions: %+v", input)
		}
	}
}

func TestEditVMAdditionalAdaptersPreservePoliciesAndReplay(t *testing.T) {
	dir := t.TempDir()
	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Gateway",
		VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, NetworkVLAN: 190}
	previous := compute.VMNetworkAdapter{VMPort: network.VMPort{
		Slot: 1, VLAN: 191, Generation: strings.Repeat("a", 64), EgressKBps: 1250,
	}}
	adapters, err := compute.NewVMAdditionalNetworkAdapters([]compute.VMNetworkAdapter{previous})
	if err != nil {
		t.Fatal(err)
	}
	vm.SetAdditionalNetworkAdapters(adapters)
	if err := compute.Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	stopped := func(context.Context, string) (string, error) { return "stopped", nil }
	check := func(context.Context, compute.Definition) error { return nil }
	replacement := previous
	replacement.VLAN, replacement.Generation, replacement.EgressKBps = 192, strings.Repeat("b", 64), 0
	change, err := compute.NewVMAdditionalNetworkAdapters([]compute.VMNetworkAdapter{replacement})
	if err != nil {
		t.Fatal(err)
	}
	request := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
		Revision: vm.Revision(), AdditionalNetworkAdapters: &change,
	}}
	if !request.Valid(vm.ID) {
		t.Fatal("valid secondary adapter edit was rejected")
	}
	next, err := editVMDefinition(t.Context(), dir, vm.ID, request, stopped, check)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := editVMDefinition(t.Context(), dir, vm.ID, request, stopped, check)
	if err != nil || replayed != next {
		t.Fatalf("replay did not preserve the result: %+v, %v", replayed, err)
	}
	current, err := compute.Load(dir, vm.ID)
	if err != nil || current.NetworkVLAN != vm.NetworkVLAN {
		t.Fatalf("secondary edit changed the primary adapter: %+v, %v", current, err)
	}
	observed := current.AdditionalNetworkAdapters.Items()
	if len(observed) != 1 || observed[0].VLAN != replacement.VLAN || observed[0].EgressKBps != previous.EgressKBps {
		t.Fatalf("port group was not updated or the outbound limit was lost: %+v", observed)
	}
	request.Revision = vm.Revision()
	request.OperationID = compute.NewID()
	if _, err := editVMDefinition(t.Context(), dir, vm.ID, request, stopped, check); err != (VMError{"vm_revision_changed"}) {
		t.Fatalf("a stale edit was not rejected: %v", err)
	}
}

func TestEditVMAdditionalAdapterTrafficControls(t *testing.T) {
	dir := t.TempDir()
	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Gateway",
		VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, NetworkVLAN: 190}
	zero := compute.VMNetworkAdapter{VMPort: network.VMPort{Slot: 1}}
	other := compute.VMNetworkAdapter{VMPort: network.VMPort{Slot: 3, EgressKBps: 75}}
	adapters, err := compute.NewVMAdditionalNetworkAdapters([]compute.VMNetworkAdapter{zero, other})
	if err != nil {
		t.Fatal(err)
	}
	vm.SetAdditionalNetworkAdapters(adapters)
	if err := compute.Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	state := "running"
	edit := func(input VMEditInput) (VMEditResult, error) {
		return editVMDefinition(t.Context(), dir, vm.ID, input, func(context.Context, string) (string, error) {
			return state, nil
		}, func(context.Context, compute.Definition) error { return nil })
	}
	rate := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{Revision: vm.Revision(),
		NetworkAdapterSlot: 1, NetworkRateOnly: true, NetworkEgressKBps: new(uint32(1250))}}
	mixed := rate
	mixed.Name = "Unexpected"
	if !rate.Valid(vm.ID) || mixed.Valid(vm.ID) {
		t.Fatal("an adapter rate edit should be limited to network settings")
	}
	if _, err := edit(rate); err != (VMError{"vm_edit_active"}) {
		t.Fatalf("changed the adapter while the VM was running: %v", err)
	}
	state = "stopped"
	result, err := edit(rate)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := edit(rate); err != nil || replay != result {
		t.Fatalf("same-operation retry changed the accepted rate: %+v, %v", replay, err)
	}
	var policy network.GuestPolicy
	policy.Priority = "low"
	policy.Addresses[0] = netip.MustParseAddr("192.0.2.10")
	policy.Rules[0] = network.GuestRule{Direction: "out", Action: "drop", Protocol: "udp", Port: 53}
	change := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{Revision: result.Revision,
		NetworkAdapterSlot: 2, NetworkPolicyOnly: true, GuestPolicy: &policy}}
	if _, err := edit(change); err != (VMError{"vm_network_adapter_missing"}) {
		t.Fatalf("an absent slot accepted a policy: %v", err)
	}
	change.NetworkAdapterSlot = 1
	if !change.Valid(vm.ID) {
		t.Fatal("valid secondary adapter policy was rejected")
	}
	if _, err := edit(change); err != nil {
		t.Fatal(err)
	}
	current, err := compute.Load(dir, vm.ID)
	if err != nil || current.GuestPolicy != vm.GuestPolicy || current.NetworkEgressKBps != vm.NetworkEgressKBps {
		t.Fatalf("secondary changes affected the primary adapter: %+v, %v", current, err)
	}
	want := zero
	want.EgressKBps, want.Policy = 1250, policy
	observed := current.AdditionalNetworkAdapters.Items()
	if len(observed) != 2 || observed[0] != want || observed[1] != other {
		t.Fatalf("traffic controls changed a different slot or did not persist: %+v", observed)
	}
}

func TestEditLiveMemoryLimitsAndReplay(t *testing.T) {
	dir := t.TempDir()
	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Dynamic memory",
		VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, MemoryBalloon: compute.MemoryBalloon{MinimumMiB: 256}}
	if err := compute.Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	state := "stopped"
	power := func(context.Context, string) (string, error) { return state, nil }
	pending := VMError{Code: "vm_memory_target_pending"}
	calls := 0
	apply := func(_ context.Context, next compute.Definition) error {
		calls++
		if saved, err := compute.Load(dir, vm.ID); err != nil || saved != next {
			t.Fatalf("QEMU was asked to apply a target before it was saved: %+v, %v", saved, err)
		}
		if calls == 1 {
			return pending
		}
		return nil
	}
	input := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{Revision: vm.Revision(), MemoryTargetMiB: new(uint64(256))}}
	mixed := input
	mixed.Name = "Unexpected"
	if !input.Valid(vm.ID) || mixed.Valid(vm.ID) {
		t.Fatal("live memory edit could change unrelated settings")
	}
	edit := func(input VMEditInput) (VMEditResult, error) {
		return editVMDefinition(t.Context(), dir, vm.ID, input, power, apply)
	}
	if _, err := edit(input); err != (VMError{"vm_memory_target_inactive"}) {
		t.Fatalf("edited target while the VM was inactive: %v", err)
	}
	state = "running"
	for _, invalid := range []uint64{255, 385} {
		outOfRange := input
		outOfRange.MemoryTargetMiB = new(invalid)
		if _, err := edit(outOfRange); err != (VMError{"vm_memory_balloon_range"}) || calls != 0 {
			t.Fatalf("edited out-of-range target %d: %v", invalid, err)
		}
	}
	if _, err := edit(input); err != pending {
		t.Fatalf("did not preserve the unconfirmed result: %v", err)
	}
	saved, err := compute.Load(dir, vm.ID)
	if err != nil || saved.MemoryBalloon.TargetMiB != 256 || saved.MemoryMiB != vm.MemoryMiB || saved.LastEditID != input.OperationID {
		t.Fatalf("pending target was not retained: %+v, %v", saved, err)
	}
	if got, err := edit(input); err != nil || got.Revision != saved.Revision() || calls != 2 {
		t.Fatalf("replay did not reconfirm the saved target: %+v, %v", got, err)
	}
	conflict := input
	conflict.MemoryTargetMiB = new(uint64(300))
	if _, err := edit(conflict); err != (VMError{"vm_edit_conflict"}) {
		t.Fatalf("the same operation changed the target: %v", err)
	}
	restore := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{Revision: saved.Revision(), MemoryTargetMiB: new(vm.MemoryMiB)}}
	if _, err := edit(restore); err != nil {
		t.Fatal(err)
	}
	if after, err := compute.Load(dir, vm.ID); err != nil || after.MemoryBalloon.TargetMiB != 0 || after.MemoryBalloon.MinimumMiB != 256 {
		t.Fatalf("raising RAM changed the configured floor: %+v, %v", after, err)
	}
}

func TestEditVMNestedVirtualizationPreservesAndClearsConfiguration(t *testing.T) {
	dir := t.TempDir()
	request := VMRequest{Name: "Nested guest", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, NestedVirtualization: true}
	machine := request.Definition(compute.NewID())
	if !machine.NestedVirtualization {
		t.Fatal("creation dropped the requested CPU profile")
	}
	if err := compute.Save(dir, machine); err != nil {
		t.Fatal(err)
	}
	state := "stopped"
	power := func(context.Context, string) (string, error) { return state, nil }
	check := func(context.Context, compute.Definition) error { return nil }
	edit := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
		Revision: machine.Revision(), Name: machine.Name, VCPUs: machine.VCPUs, MemoryMiB: 512,
	}}
	first, err := editVMDefinition(t.Context(), dir, machine.ID, edit, power, check)
	if err != nil {
		t.Fatal(err)
	}
	if saved, err := compute.Load(dir, machine.ID); err != nil || !saved.NestedVirtualization {
		t.Fatalf("older edit did not preserve the CPU profile: %+v, %v", saved, err)
	}
	edit.OperationID, edit.Revision = compute.NewID(), first.Revision
	edit.NestedVirtualization = new(false)
	state = "running"
	if _, err := editVMDefinition(t.Context(), dir, machine.ID, edit, power, check); err != (VMError{"vm_edit_active"}) {
		t.Fatalf("changed the live CPU profile: %v", err)
	}
	state = "stopped"
	if _, err := editVMDefinition(t.Context(), dir, machine.ID, edit, power, check); err != nil {
		t.Fatal(err)
	}
	if saved, err := compute.Load(dir, machine.ID); err != nil || saved.NestedVirtualization {
		t.Fatalf("explicit disable did not clear the CPU profile: %+v, %v", saved, err)
	}
}

func TestEditVMStoragePolicyKeepsNativeDisk(t *testing.T) {
	dir := t.TempDir()
	initial := compute.Definition{Version: compute.ZFSVolumeVersion, ID: compute.NewID(), Name: "Existing ZFS VM",
		VCPUs: 1, MemoryMiB: 256, DiskGiB: 12, ZFSVolume: storage.VMVolumeRef{PoolGUID: "1", VolumeGUID: "2"}}
	if err := compute.Save(dir, initial); err != nil {
		t.Fatal(err)
	}
	policy := compute.StoragePolicyAssignment{ID: compute.NewID(), Revision: 3, Name: "Protected",
		Constraints: storage.VMStorageConstraints{Media: storage.VMStorageAny, VdevFailures: 1}}
	request := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
		Revision: initial.Revision(), Name: initial.Name, VCPUs: initial.VCPUs, MemoryMiB: initial.MemoryMiB,
		StoragePolicy: &VMStoragePolicyEdit{ID: policy.ID, Revision: policy.Revision,
			Placement: &VMStoragePlacement{Policy: policy, PoolGUID: "3"}},
	}}
	state := func(context.Context, string) (string, error) { return "stopped", nil }
	verifyCalls := 0
	check := func(_ context.Context, next compute.Definition) error {
		verifyCalls++
		if next.StoragePolicy != policy || next.ZFSVolume != initial.ZFSVolume {
			t.Fatalf("would change the disk or save a different policy: %+v", next)
		}
		return nil
	}
	if _, err := editVMDefinition(t.Context(), dir, initial.ID, request, state, check); err != (VMError{storage.VMStoragePolicyMismatch}) {
		t.Fatalf("a placement for another pool was accepted: %v", err)
	}
	request.StoragePolicy.Placement.PoolGUID = initial.ZFSVolume.PoolGUID
	saved, err := editVMDefinition(t.Context(), dir, initial.ID, request, state, check)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := editVMDefinition(t.Context(), dir, initial.ID, request, state, check); err != nil || again != saved || verifyCalls != 1 {
		t.Fatalf("policy replay changed the saved edit: %+v %v", again, err)
	}
	request.OperationID, request.Revision = compute.NewID(), saved.Revision
	request.StoragePolicy = &VMStoragePolicyEdit{}
	if _, err := editVMDefinition(t.Context(), dir, initial.ID, request, state, func(_ context.Context, next compute.Definition) error {
		if next.StoragePolicy != (compute.StoragePolicyAssignment{}) {
			t.Fatal("policy was not removed")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	after, err := compute.Load(dir, initial.ID)
	if err != nil || after.StoragePolicy.Valid() || after.ZFSVolume != initial.ZFSVolume || after.DiskGiB != initial.DiskGiB {
		t.Fatalf("policy removal changed the existing disk: %+v, %v", after, err)
	}
}

func TestEditVMRetainsDiskAndRejectsStaleRevision(t *testing.T) {
	dir := t.TempDir()
	initial := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Legacy VM", VCPUs: 1, MemoryMiB: 256, DiskGiB: 12,
		FinishedInstallation: compute.ISOAttachment{Name: "original.iso", SHA256: strings.Repeat("a", 64), Temporary: true},
		FinishedCacheID:      compute.NewID()}
	if err := compute.Save(dir, initial); err != nil {
		t.Fatal(err)
	}
	state := "running"
	checkErr := error(nil)
	states := func(context.Context, string) (string, error) { return state, nil }
	check := func(context.Context, compute.Definition) error { return checkErr }
	request := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
		Revision: initial.Revision(), Name: "Edited VM", VCPUs: 2, MemoryMiB: 512, NetworkVLAN: 3, NetworkGeneration: strings.Repeat("b", 64),
		BootOrder:         new(compute.BootOrder("network,disk,cdrom")),
		NetworkEgressKBps: new(uint32(1250)),
	}}
	edit := func(input VMEditInput, reason string) VMEditResult {
		t.Helper()
		if !input.Valid(initial.ID) {
			t.Fatal("invalid fixture")
		}
		result, err := editVMDefinition(t.Context(), dir, initial.ID, input, states, check)
		if reason != "" {
			var failure VMError
			if !errors.As(err, &failure) || failure.Code != reason {
				t.Fatalf("want %s, got %v", reason, err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		return result
	}
	edit(request, "vm_edit_active")
	state = "stopped"
	checkErr = VMError{"port_group_plan_changed"}
	edit(request, "port_group_plan_changed")
	if checked, err := compute.Load(dir, initial.ID); err != nil || checked != initial {
		t.Fatalf("rejected edit changed definition: %+v %v", checked, err)
	}
	checkErr = nil
	first := edit(request, "")
	after, err := compute.Load(dir, initial.ID)
	if err != nil || after.Name != "Edited VM" || after.VCPUs != 2 || after.MemoryMiB != 512 || after.NetworkVLAN != 3 ||
		after.BootOrder != *request.BootOrder || after.NetworkEgressKBps != *request.NetworkEgressKBps ||
		after.DiskGiB != initial.DiskGiB || after.AttachedISO() != initial.AttachedISO() || after.FinishedInstallation != initial.FinishedInstallation ||
		after.FinishedCacheID != initial.FinishedCacheID || after.Revision() != first.Revision || after.Revision() == initial.Revision() {
		t.Fatalf("wrong persisted definition: %+v %v", after, err)
	}
	state = "running"
	if got := edit(request, ""); got != first {
		t.Fatalf("lost response replay: %+v vs %+v", got, first)
	}
	changed := request
	changed.Name = "different payload"
	edit(changed, "vm_edit_conflict")
	changed.OperationID = compute.NewID()
	edit(changed, "vm_revision_changed")
	state = "stopped"
	revert := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{Revision: first.Revision,
		Name: initial.Name, VCPUs: initial.VCPUs, MemoryMiB: initial.MemoryMiB}}
	reverted := edit(revert, "")
	if reverted.Revision == initial.Revision() {
		t.Fatal("restoring earlier values also restored their old revision")
	}
	if saved, err := compute.Load(dir, initial.ID); err != nil || saved.BootOrder != *request.BootOrder || saved.NetworkEgressKBps != *request.NetworkEgressKBps {
		t.Fatalf("an older client cleared saved VM settings: %+v %v", saved, err)
	}
	revert.OperationID, revert.Revision, revert.BootOrder = compute.NewID(), reverted.Revision, new(compute.BootOrder)
	revert.NetworkEgressKBps = new(uint32)
	edit(revert, "")
	if saved, err := compute.Load(dir, initial.ID); err != nil || saved.BootOrder != "" || saved.NetworkEgressKBps != 0 {
		t.Fatalf("explicit reset of VM settings was not saved: %+v %v", saved, err)
	}
	edit(request, "vm_revision_changed")
}

func TestEditVMProtectionWhileRunning(t *testing.T) {
	dir := t.TempDir()
	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Protected guest", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1}
	if err := compute.Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	input := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
		Revision: vm.Revision(), Name: vm.Name, VCPUs: vm.VCPUs, MemoryMiB: vm.MemoryMiB,
		Protection: &compute.VMProtection{Delete: true, Shutdown: true},
	}}
	state := func(context.Context, string) (string, error) { return "running", nil }
	check := func(context.Context, compute.Definition) error { return nil }
	withCPU := input
	withCPU.VCPUs++
	if _, err := editVMDefinition(t.Context(), dir, vm.ID, withCPU, state, check); err != (VMError{"vm_edit_active"}) {
		t.Fatalf("a live protection update also changed hardware: %v", err)
	}
	result, err := editVMDefinition(t.Context(), dir, vm.ID, input, state, check)
	if err != nil {
		t.Fatal(err)
	}
	if saved, err := compute.Load(dir, vm.ID); err != nil || saved.Protection != *input.Protection || saved.Revision() != result.Revision {
		t.Fatalf("running guest protection was not persisted: %+v %v", saved, err)
	}
	if _, err := deleteVM(t.Context(), dir, vm.ID, VMDeleteInput{OperationID: compute.NewID(),
		VMDelete: VMDelete{Name: vm.Name, Revision: result.Revision, DiskPolicy: "keep"}}, vmDeletionOperations{}); err != (VMError{"vm_delete_protected"}) {
		t.Fatalf("protected definition was deletable: %v", err)
	}
	input.OperationID, input.Revision, input.Protection = compute.NewID(), result.Revision, &compute.VMProtection{}
	if _, err := editVMDefinition(t.Context(), dir, vm.ID, input, state, check); err != nil {
		t.Fatalf("could not remove protection from the running VM: %v", err)
	}
	if saved, err := compute.Load(dir, vm.ID); err != nil || saved.Protection != (compute.VMProtection{}) {
		t.Fatalf("running guest protection was not removed: %+v %v", saved, err)
	}
}

func TestEditVMCPUTopologyTracksVCPUCount(t *testing.T) {
	dir := t.TempDir()
	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "CPU topology fixture", VCPUs: 6, MemoryMiB: 384, DiskGiB: 1}
	if err := compute.Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	state := func(context.Context, string) (string, error) { return "stopped", nil }
	check := func(context.Context, compute.Definition) error { return nil }
	topology := compute.CPUTopology{Sockets: 2, Cores: 3, Threads: 1}
	input := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
		Revision: vm.Revision(), Name: vm.Name, VCPUs: vm.VCPUs, MemoryMiB: vm.MemoryMiB, CPUTopology: &topology,
	}}
	result, err := editVMDefinition(t.Context(), dir, vm.ID, input, state, check)
	if err != nil {
		t.Fatal(err)
	}
	input.OperationID, input.Revision, input.VCPUs, input.CPUTopology = compute.NewID(), result.Revision, 4, nil
	if _, err := editVMDefinition(t.Context(), dir, vm.ID, input, state, check); err != (VMError{"invalid_vm_cpu_topology"}) {
		t.Fatalf("old client changed the CPU count without adapting the stored topology: %v", err)
	}
	if saved, err := compute.Load(dir, vm.ID); err != nil || saved.VCPUs != 6 || saved.CPUTopology != topology {
		t.Fatalf("rejected edit changed the topology: %+v %v", saved, err)
	}
	input.CPUTopology = new(compute.CPUTopology)
	if _, err := editVMDefinition(t.Context(), dir, vm.ID, input, state, check); err != nil {
		t.Fatalf("could not restore automatic CPU topology: %v", err)
	}
	if saved, err := compute.Load(dir, vm.ID); err != nil || saved.VCPUs != 4 || saved.CPUTopology != (compute.CPUTopology{}) {
		t.Fatalf("automatic CPU topology was not saved: %+v %v", saved, err)
	}
}

func TestEditVMCPUPolicyPreservesQuotaForOlderClients(t *testing.T) {
	dir := t.TempDir()
	vm := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "CPU policy fixture", VCPUs: 4, MemoryMiB: 384, DiskGiB: 1}
	if err := compute.Save(dir, vm); err != nil {
		t.Fatal(err)
	}
	stopped := func(context.Context, string) (string, error) { return "stopped", nil }
	running := func(context.Context, string) (string, error) { return "running", nil }
	check := func(context.Context, compute.Definition) error { return nil }
	policy := compute.CPUPolicy{Weight: 250, QuotaPercent: 300}
	input := VMEditInput{OperationID: compute.NewID(), VMEdit: VMEdit{
		Revision: vm.Revision(), Name: vm.Name, VCPUs: vm.VCPUs, MemoryMiB: vm.MemoryMiB, CPUPolicy: &policy,
	}}
	if _, err := editVMDefinition(t.Context(), dir, vm.ID, input, running, check); err != (VMError{"vm_edit_active"}) {
		t.Fatalf("changed CPU limits for a running VM: %v", err)
	}
	result, err := editVMDefinition(t.Context(), dir, vm.ID, input, stopped, check)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := editVMDefinition(t.Context(), dir, vm.ID, input, stopped, check); err != nil || replay != result {
		t.Fatalf("retry changed the saved operation: %+v %v", replay, err)
	}
	input.OperationID, input.Revision, input.VCPUs, input.CPUPolicy = compute.NewID(), result.Revision, 2, nil
	if _, err := editVMDefinition(t.Context(), dir, vm.ID, input, stopped, check); err != (VMError{"invalid_vm_cpu_policy"}) {
		t.Fatalf("old client lowered CPU count below the saved quota: %v", err)
	}
	if saved, err := compute.Load(dir, vm.ID); err != nil || saved.VCPUs != 4 || saved.CPUPolicy != policy {
		t.Fatalf("rejected edit changed the CPU policy: %+v %v", saved, err)
	}
	defaults := compute.CPUPolicy{Weight: 100}
	input.CPUPolicy = &defaults
	if _, err := editVMDefinition(t.Context(), dir, vm.ID, input, stopped, check); err != nil {
		t.Fatalf("could not restore the default weight and remove quota: %v", err)
	}
	if saved, err := compute.Load(dir, vm.ID); err != nil || saved.VCPUs != 2 || saved.CPUPolicy != defaults {
		t.Fatalf("default policy was not saved: %+v %v", saved, err)
	}
}

//go:build linux

package compute

import (
	"errors"
	"strings"
	"testing"

	"virtualization-platform/cluster-engine"
)

func TestVMStartupAdmissionCountsCurrentInvocations(t *testing.T) {
	claims, definitions := t.TempDir(), t.TempDir()
	policy := cluster.HAStartupPolicy{Budget: cluster.HAHostBudget{
		GuestLimit: cluster.HAResources{VCPUs: 4, MemoryMiB: 1024},
		Available:  cluster.HAResources{VCPUs: 2, MemoryMiB: 512},
	}}
	existing := Definition{Version: Version, ID: NewID(), Name: "Existing guest", VCPUs: 1, MemoryMiB: 256, DiskGiB: 1}
	if err := Save(definitions, existing); err != nil {
		t.Fatal(err)
	}
	old := strings.Repeat("a", 32)
	if err := recordVMStartupClaim(claims, existing.ID, old); err != nil {
		t.Fatal(err)
	}
	units := []vmStartupUnit{{id: existing.ID, state: "activating", invocation: old}}
	requested := Definition{ID: NewID()}
	for _, use := range []cluster.HAResources{{VCPUs: 2, MemoryMiB: 128}, {VCPUs: 1, MemoryMiB: 384}} {
		requested.VCPUs, requested.MemoryMiB = uint(use.VCPUs), use.MemoryMiB
		if err := checkVMLaunchBudget(requested, policy, units, claims, definitions); !errors.Is(err, ErrVMHAReserve) {
			t.Fatalf("an admitted invocation was ignored when checking %+v: %v", use, err)
		}
	}
	units[0].invocation = strings.Repeat("b", 32)
	if err := checkVMLaunchBudget(requested, policy, units, claims, definitions); err != nil {
		t.Fatalf("a reservation from an older invocation blocked the new start: %v", err)
	}
	units[0].state = "active"
	if err := checkVMLaunchBudget(requested, policy, units, claims, definitions); !errors.Is(err, ErrVMHAReserve) {
		t.Fatalf("an already running VM without a current claim was ignored: %v", err)
	}
}

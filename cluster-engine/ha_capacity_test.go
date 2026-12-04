package cluster

import (
	"slices"
	"testing"
)

const (
	capacityA = "00000000-0000-4000-8000-000000000001"
	capacityB = "00000000-0000-4000-8000-000000000002"
	capacityC = "00000000-0000-4000-8000-000000000003"
	capacityD = "00000000-0000-4000-8000-000000000004"
)

func TestHAAdmissionChecksLossOfReservedHosts(t *testing.T) {
	plan := HAAdmissionPlan{Failures: 1, Hosts: []HAHostBudget{
		{NodeID: capacityA, Available: HAResources{VCPUs: 2, MemoryMiB: 2048}},
		{NodeID: capacityB, Available: HAResources{VCPUs: 2, MemoryMiB: 2048}},
		{NodeID: capacityC, Available: HAResources{VCPUs: 2, MemoryMiB: 2048}},
	}}
	vm := HAProtection{VM: VM{ID: capacityD}, Plan: &HAPlan{
		Source: Claim{Owner: NodeBoot{NodeID: capacityA}}, Destinations: []string{capacityB},
		Resources: HAResources{VCPUs: 1, MemoryMiB: 1024},
	}}
	result, err := assessHAAdmission(t.Context(), plan, []HAProtection{vm})
	if err != nil || !result.Covered || result.CheckedScenarios != 4 {
		t.Fatalf("N+1 did not cover three single-host outages: %+v, %v", result, err)
	}
	plan.Failures = 2
	result, err = assessHAAdmission(t.Context(), plan, []HAProtection{vm})
	if err != nil || result.Covered || result.VMID != vm.VM.ID ||
		!slices.Equal(result.FailedHosts, []string{capacityA, capacityB}) {
		t.Fatalf("N+2 ignored the loss of the approved spare: %+v, %v", result, err)
	}
	vm.Plan.Destinations = append(vm.Plan.Destinations, capacityC)
	result, err = assessHAAdmission(t.Context(), plan, []HAProtection{vm})
	if err != nil || !result.Covered || result.CheckedScenarios != 7 {
		t.Fatalf("N+2 did not cover all singles and pairs: %+v, %v", result, err)
	}
	vm.Plan.Resources = HAResources{}
	result, err = assessHAAdmission(t.Context(), plan, []HAProtection{vm})
	if err != nil || result.Covered || result.Reason != "unmeasured_workload" {
		t.Fatalf("admission accepted an older policy without measured workload: %+v, %v", result, err)
	}
}

func TestHACapacitySearchRecoversFromGreedyConflict(t *testing.T) {
	hosts := []HAHostBudget{
		{NodeID: capacityA, Available: HAResources{VCPUs: 4, MemoryMiB: 4096}},
		{NodeID: capacityB, Available: HAResources{VCPUs: 4, MemoryMiB: 4096}},
		{NodeID: capacityC, Available: HAResources{VCPUs: 4, MemoryMiB: 4096}},
		{NodeID: capacityD, Available: HAResources{VCPUs: 3, MemoryMiB: 3072}},
	}
	workloads := []haCapacityWorkload{
		{source: 0, destinations: []int{2, 3}, required: HAResources{VCPUs: 2, MemoryMiB: 2048}},
		{source: 1, destinations: []int{2, 3}, required: HAResources{VCPUs: 3, MemoryMiB: 1024}},
		{source: 0, destinations: []int{2, 3}, required: HAResources{VCPUs: 1, MemoryMiB: 3072}},
	}
	fit, _, err := assessHAFailure(t.Context(), hosts, workloads, 0, 1)
	if err != nil || !fit {
		t.Fatalf("a non-greedy CPU and RAM allocation should fit: %v, %v", fit, err)
	}
	hosts[2].Available.MemoryMiB--
	fit, _, err = assessHAFailure(t.Context(), hosts, workloads, 0, 1)
	if err != nil || fit {
		t.Fatalf("a plan could not assign complete guests to approved hosts: %v, %v", fit, err)
	}
}

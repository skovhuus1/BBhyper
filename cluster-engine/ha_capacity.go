package cluster

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
)

var (
	ErrHAAdmissionInvalid  = errors.New("invalid HA capacity policy")
	ErrHAAdmissionConflict = errors.New("the HA capacity policy or workload changed")
	ErrHAAdmissionDenied   = errors.New("the required HA capacity cannot be reserved")
)

type HAResources struct {
	VCPUs     uint64 `json:"vcpus"`
	MemoryMiB uint64 `json:"memoryMiB"`
}

func (r HAResources) valid() bool {
	return r.VCPUs > 0 && r.VCPUs <= math.MaxUint32 && r.MemoryMiB > 0 && r.MemoryMiB <= math.MaxInt64>>20
}

func (r HAResources) subtract(required HAResources) (HAResources, bool) {
	if required.VCPUs > r.VCPUs || required.MemoryMiB > r.MemoryMiB {
		return r, false
	}
	return HAResources{VCPUs: r.VCPUs - required.VCPUs, MemoryMiB: r.MemoryMiB - required.MemoryMiB}, true
}

type HAHostBudget struct {
	NodeID     string      `json:"nodeId"`
	Available  HAResources `json:"available"`
	GuestLimit HAResources `json:"guestLimit,omitzero"`
}

type HAAdmissionPlan struct {
	Failures int            `json:"failures"`
	Hosts    []HAHostBudget `json:"hosts"`
}

func (plan HAAdmissionPlan) valid() bool {
	if (plan.Failures != 1 && plan.Failures != 2) || len(plan.Hosts) <= plan.Failures {
		return false
	}
	known := make(map[string]bool, len(plan.Hosts))
	for _, host := range plan.Hosts {
		if !uuidPattern.MatchString(host.NodeID) || !host.Available.valid() || known[host.NodeID] {
			return false
		}
		if host.GuestLimit != (HAResources{}) {
			if _, fits := host.GuestLimit.subtract(host.Available); !host.GuestLimit.valid() || !fits {
				return false
			}
		}
		known[host.NodeID] = true
	}
	return true
}

type HAAdmissionReport struct {
	Covered          bool     `json:"covered"`
	CheckedScenarios int      `json:"checkedScenarios"`
	FailedHosts      []string `json:"failedHosts,omitempty"`
	VMID             string   `json:"vmId,omitempty"`
	Reason           string   `json:"reason,omitempty"`
}

type HAAdmissionError struct {
	Report HAAdmissionReport
}

func (err *HAAdmissionError) Unwrap() error { return ErrHAAdmissionDenied }

func (err *HAAdmissionError) Error() string {
	report := err.Report
	switch {
	case report.VMID != "":
		return fmt.Sprintf("%s: VM %s (%s)", ErrHAAdmissionDenied, report.VMID, report.Reason)
	case len(report.FailedHosts) != 0:
		return fmt.Sprintf("%s for failure of hosts %v (%s)", ErrHAAdmissionDenied, report.FailedHosts, report.Reason)
	default:
		return fmt.Sprintf("%s (%s)", ErrHAAdmissionDenied, report.Reason)
	}
}

type haCapacityWorkload struct {
	vm           string
	source       int
	destinations []int
	required     HAResources
}

// assessHAAdmission checks the approved home layout and every allowed single
// or pair of host losses. Each affected VM must fit on one approved survivor.
func assessHAAdmission(ctx context.Context, plan HAAdmissionPlan, policies []HAProtection) (HAAdmissionReport, error) {
	if !plan.valid() {
		return HAAdmissionReport{}, ErrHAAdmissionInvalid
	}
	hostIndex := make(map[string]int, len(plan.Hosts))
	for i, host := range plan.Hosts {
		hostIndex[host.NodeID] = i
	}
	workloads := make([]haCapacityWorkload, 0, len(policies))
	for _, policy := range policies {
		if policy.Plan == nil {
			continue
		}
		if !policy.Plan.Resources.valid() {
			return HAAdmissionReport{VMID: policy.VM.ID, Reason: "unmeasured_workload"}, nil
		}
		source, ok := hostIndex[policy.Plan.Source.Owner.NodeID]
		if !ok {
			return HAAdmissionReport{VMID: policy.VM.ID, Reason: "unknown_source_budget"}, nil
		}
		workload := haCapacityWorkload{vm: policy.VM.ID, source: source, required: policy.Plan.Resources}
		for _, node := range policy.Plan.Destinations {
			destination, ok := hostIndex[node]
			if !ok {
				return HAAdmissionReport{VMID: policy.VM.ID, Reason: "unknown_destination_budget"}, nil
			}
			workload.destinations = append(workload.destinations, destination)
		}
		workloads = append(workloads, workload)
	}
	result := HAAdmissionReport{}
	scenario := func(first, second int) (bool, error) {
		result.CheckedScenarios++
		fits, vm, err := assessHAFailure(ctx, plan.Hosts, workloads, first, second)
		if err != nil || fits {
			return fits, err
		}
		result.VMID, result.Reason = vm, "insufficient_capacity"
		if first >= 0 {
			result.FailedHosts = append(result.FailedHosts, plan.Hosts[first].NodeID)
		}
		if second >= 0 {
			result.FailedHosts = append(result.FailedHosts, plan.Hosts[second].NodeID)
		}
		return false, nil
	}
	if fits, err := scenario(-1, -1); err != nil || !fits {
		return result, err
	}
	for i := range plan.Hosts {
		if fits, err := scenario(i, -1); err != nil || !fits {
			return result, err
		}
	}
	if plan.Failures == 2 {
		for i := range plan.Hosts {
			for j := i + 1; j < len(plan.Hosts); j++ {
				if fits, err := scenario(i, j); err != nil || !fits {
					return result, err
				}
			}
		}
	}
	result.Covered = true
	return result, nil
}

func assessHAFailure(ctx context.Context, hosts []HAHostBudget, workloads []haCapacityWorkload, first, second int) (bool, string, error) {
	if err := ctx.Err(); err != nil {
		return false, "", err
	}
	remaining := make([]HAResources, len(hosts))
	for i, host := range hosts {
		if i != first && i != second {
			remaining[i] = host.Available
		}
	}
	var displaced []haCapacityWorkload
	for _, workload := range workloads {
		if workload.source == first || workload.source == second {
			displaced = append(displaced, workload)
			continue
		}
		available, fits := remaining[workload.source].subtract(workload.required)
		if !fits {
			return false, workload.vm, nil
		}
		remaining[workload.source] = available
	}
	return fitDisplacedHAWorkloads(ctx, remaining, displaced)
}

func fitDisplacedHAWorkloads(ctx context.Context, remaining []HAResources, displaced []haCapacityWorkload) (bool, string, error) {
	// Remove destinations that can never carry the whole VM in this scenario.
	// Trying the most constrained VMs first reduces the search without making
	// a greedy placement a prerequisite for admission.
	for i := range displaced {
		workload := &displaced[i]
		var eligible []int
		for _, dest := range workload.destinations {
			if _, fits := remaining[dest].subtract(workload.required); fits {
				eligible = append(eligible, dest)
			}
		}
		if len(eligible) == 0 {
			return false, workload.vm, nil
		}
		workload.destinations = eligible
	}
	slices.SortStableFunc(displaced, func(a, b haCapacityWorkload) int {
		return len(a.destinations) - len(b.destinations)
	})
	fits, err := placeHAWorkloads(ctx, remaining, displaced)
	return fits, "", err
}

func placeHAWorkloads(ctx context.Context, remaining []HAResources, workloads []haCapacityWorkload) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if len(workloads) == 0 {
		return true, nil
	}
	workload := workloads[0]
	for _, dest := range workload.destinations {
		original := remaining[dest]
		next, fits := original.subtract(workload.required)
		if !fits {
			continue
		}
		remaining[dest] = next
		placed, err := placeHAWorkloads(ctx, remaining, workloads[1:])
		remaining[dest] = original
		if placed || err != nil {
			return placed, err
		}
	}
	return false, nil
}

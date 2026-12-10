package backup

import (
	"net/netip"
	"time"
)

type ReplicaNetworkExerciseVM struct {
	ReplicaRestoreCheckRequest
	ReplicaExerciseNetwork
	DependsOn []string `json:"dependsOn,omitempty"`
}

type ReplicaExerciseNetwork struct {
	Segment       string `json:"segment"`
	IPv4          string `json:"ipv4"`
	ConfigureIPv4 bool   `json:"configureIpv4,omitempty"`
}

type ReplicaNetworkExerciseRequest struct {
	VMs []ReplicaNetworkExerciseVM `json:"vms"`
}

const ReplicaNetworkExerciseRecordLimit = 256 * 1024

func (input ReplicaNetworkExerciseRequest) Valid() bool {
	earlier := make(map[string]bool, len(input.VMs))
	networks := make([]ReplicaExerciseNetwork, 0, len(input.VMs))
	for _, vm := range input.VMs {
		if !vm.Valid() || earlier[vm.VMID] || len(vm.DependsOn) > len(earlier) {
			return false
		}
		networks = append(networks, vm.ReplicaExerciseNetwork)
		dependencies := make(map[string]bool, len(vm.DependsOn))
		for _, dependency := range vm.DependsOn {
			if !earlier[dependency] || dependencies[dependency] {
				return false
			}
			dependencies[dependency] = true
		}
		earlier[vm.VMID] = true
	}
	return ValidReplicaExerciseNetworks(networks)
}

func ValidReplicaExerciseNetworks(networks []ReplicaExerciseNetwork) bool {
	if len(networks) == 0 || len(networks) > 128 {
		return false
	}
	addresses := make(map[string]bool, len(networks))
	segments := make(map[string]netip.Prefix)
	for _, mapping := range networks {
		prefix, err := netip.ParsePrefix(mapping.IPv4)
		if !ValidStateName(mapping.Segment) || err != nil || !prefix.Addr().Is4() ||
			!prefix.Addr().IsGlobalUnicast() || prefix.String() != mapping.IPv4 {
			return false
		}
		subnet := prefix.Masked()
		if prefix.Bits() < 31 && (prefix.Addr() == subnet.Addr() || isIPv4Broadcast(prefix)) {
			return false
		}
		if previous, found := segments[mapping.Segment]; found && previous != subnet {
			return false
		}
		segments[mapping.Segment] = subnet
		address := mapping.Segment + "/" + prefix.Addr().String()
		if addresses[address] {
			return false
		}
		addresses[address] = true
	}
	return true
}

func isIPv4Broadcast(prefix netip.Prefix) bool {
	next := prefix.Addr().Next()
	return !next.IsValid() || !prefix.Contains(next)
}

type ReplicaNetworkExerciseStep struct {
	VMID            string                     `json:"vmId"`
	PointID         string                     `json:"pointId"`
	State           string                     `json:"state"`
	ErrorCode       string                     `json:"errorCode,omitempty"`
	AddressVerified bool                       `json:"addressVerified"`
	Result          *ReplicaRestoreCheckStatus `json:"result,omitempty"`
}

type ReplicaNetworkExerciseStatus struct {
	State            string                       `json:"state"`
	StartedAt        time.Time                    `json:"startedAt,omitzero"`
	FinishedAt       time.Time                    `json:"finishedAt,omitzero"`
	ErrorCode        string                       `json:"errorCode,omitempty"`
	CleanupCompleted bool                         `json:"cleanupCompleted"`
	ActualRPOSeconds *int64                       `json:"actualRpoSeconds,omitempty"`
	ActualRTOSeconds *int64                       `json:"actualRtoSeconds,omitempty"`
	Steps            []ReplicaNetworkExerciseStep `json:"steps,omitempty"`
	Observations     []ReplicaExerciseObservation `json:"observations,omitempty"`
}

// Distributed exercises use a single management clock for dependency order
// and recovery timing. The original host receipts retain their own clocks.
type ReplicaExerciseObservation struct {
	DecisionAt time.Time `json:"decisionAt"`
	ReadyAt    time.Time `json:"readyAt,omitzero"`
	StoppedAt  time.Time `json:"stoppedAt,omitzero"`
}

func (status ReplicaNetworkExerciseStatus) Valid(input ReplicaNetworkExerciseRequest) bool {
	if !input.Valid() || len(status.Observations) != 0 {
		return false
	}
	if status.State == "pending" {
		return status.StartedAt.IsZero() && status.FinishedAt.IsZero() && status.ErrorCode == "" &&
			!status.CleanupCompleted && len(status.Steps) == 0 && status.ActualRPOSeconds == nil && status.ActualRTOSeconds == nil
	}
	if status.StartedAt.IsZero() || status.FinishedAt.Before(status.StartedAt) {
		return false
	}
	if len(status.Steps) == 0 {
		return status.State == "failed" && status.ErrorCode == "backup_check_unavailable" && status.CleanupCompleted &&
			status.ActualRPOSeconds == nil && status.ActualRTOSeconds == nil
	}
	if len(status.Steps) != len(input.VMs) || !status.CleanupCompleted && status.ErrorCode != "backup_check_cleanup_failed" {
		return false
	}
	var oldest, lastReady time.Time
	allPassed, allCaptured := true, true
	completed := make(map[string]bool, len(input.VMs))
	readyBefore := make(map[string]time.Time, len(input.VMs))
	for i, step := range status.Steps {
		vm := input.VMs[i]
		if step.VMID != vm.VMID || step.PointID != vm.PointID {
			return false
		}
		dependenciesPassed := true
		for _, dependency := range vm.DependsOn {
			dependenciesPassed = dependenciesPassed && completed[dependency]
		}
		if step.State == "skipped" {
			if dependenciesPassed || step.ErrorCode != "vm_recovery_dependency_failed" || step.Result != nil || step.AddressVerified {
				return false
			}
			allPassed, allCaptured = false, false
			continue
		}
		if step.Result == nil || step.Result.State != step.State || step.Result.ErrorCode != step.ErrorCode {
			return false
		}
		report := step.Result.Report
		for _, dependency := range vm.DependsOn {
			ready := readyBefore[dependency]
			if ready.IsZero() || (report != nil && report.StartedAt.Before(ready)) {
				return false
			}
		}
		if report == nil {
			if step.State != "failed" || !RestoreCheckFailure(step.ErrorCode) || step.AddressVerified ||
				!step.Result.CapturedAt.IsZero() || step.Result.ActualRPOSeconds != nil || step.Result.ActualRTOSeconds != nil {
				return false
			}
			allPassed, allCaptured = false, false
			continue
		}
		if !step.Result.Valid(report.ID, vm.ReplicaRestoreCheckRequest) {
			return false
		}
		readyBefore[vm.VMID] = report.ReadyAt
		if step.State == "completed" {
			if !step.AddressVerified {
				return false
			}
			completed[vm.VMID] = true
			if report.ReadyAt.After(lastReady) {
				lastReady = report.ReadyAt
			}
		} else if step.State == "failed" {
			allPassed = false
		} else {
			return false
		}
		captured := step.Result.CapturedAt
		allCaptured = allCaptured && !captured.After(status.StartedAt)
		if oldest.IsZero() || captured.Before(oldest) {
			oldest = captured
		}
	}
	var rpo *int64
	if allCaptured {
		rpo = RecoverySeconds(oldest, status.StartedAt)
	}
	if !sameRecoverySeconds(status.ActualRPOSeconds, rpo) {
		return false
	}
	if allPassed && status.CleanupCompleted {
		return status.State == "completed" && status.ErrorCode == "" &&
			sameRecoverySeconds(status.ActualRTOSeconds, RecoverySeconds(status.StartedAt, lastReady))
	}
	return status.State == "failed" && status.ActualRTOSeconds == nil &&
		(status.ErrorCode == "backup_check_failed" || status.ErrorCode == "backup_check_cleanup_failed")
}

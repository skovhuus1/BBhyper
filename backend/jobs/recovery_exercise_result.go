package jobs

import (
	"reflect"
	"time"

	"virtualization-platform/backup-engine"
)

func (request preparedNetworkRecovery) validateDistributedResult(status backup.ReplicaNetworkExerciseStatus) bool {
	if !request.valid() || len(status.Steps) != len(request.VMs) || len(status.Observations) != len(request.VMs) ||
		status.StartedAt.IsZero() || status.FinishedAt.Before(status.StartedAt) {
		return false
	}
	positions := make(map[string]int, len(request.VMs))
	previous := status.StartedAt
	for i, vm := range request.VMs {
		step, observation := status.Steps[i], status.Observations[i]
		if !step.ValidParticipantStep(vm, true) ||
			observation.DecisionAt.Before(previous) || observation.DecisionAt.After(status.FinishedAt) ||
			!validExerciseObservation(step, observation, status.FinishedAt) {
			return false
		}
		if step.Result != nil && step.Result.Report != nil && !step.Result.CapturedAt.Equal(request.CapturedAt[i]) {
			return false
		}
		blocked := false
		for _, dependency := range vm.DependsOn {
			required := status.Observations[positions[dependency]]
			blocked = blocked || required.ReadyAt.IsZero() || required.ReadyAt.After(observation.DecisionAt) ||
				(!required.StoppedAt.IsZero() && !required.StoppedAt.After(observation.DecisionAt))
		}
		if blocked != (step.State == "skipped") {
			return false
		}
		positions[vm.VMID] = i
		previous = observation.DecisionAt
		if !observation.ReadyAt.IsZero() {
			previous = observation.ReadyAt
		}
	}
	expected := status
	setDistributedExerciseOutcome(&expected)
	return status.State == expected.State && status.ErrorCode == expected.ErrorCode &&
		status.CleanupCompleted == expected.CleanupCompleted &&
		equalExerciseSeconds(status.ActualRPOSeconds, expected.ActualRPOSeconds) &&
		equalExerciseSeconds(status.ActualRTOSeconds, expected.ActualRTOSeconds)
}

func validExerciseObservation(step backup.ReplicaNetworkExerciseStep, observation backup.ReplicaExerciseObservation, finished time.Time) bool {
	if observation.ReadyAt.IsZero() {
		return step.State != "completed" && observation.StoppedAt.IsZero() &&
			(step.Result == nil || step.Result.Report == nil || step.Result.Report.ReadyAt.IsZero())
	}
	if observation.ReadyAt.Before(observation.DecisionAt) || observation.ReadyAt.After(finished) ||
		step.Result == nil || step.Result.Report == nil || step.Result.Report.ReadyAt.IsZero() || !step.AddressVerified {
		return false
	}
	if !observation.StoppedAt.IsZero() {
		return step.State == "failed" && !observation.StoppedAt.Before(observation.ReadyAt) &&
			!observation.StoppedAt.After(finished)
	}
	return step.State == "completed" || step.ErrorCode == "backup_check_cleanup_failed"
}

func setDistributedExerciseOutcome(status *backup.ReplicaNetworkExerciseStatus) {
	status.ActualRPOSeconds, status.ActualRTOSeconds = nil, nil
	status.CleanupCompleted = true
	allPassed, allCaptured := true, true
	var oldest, lastReady time.Time
	for i, step := range status.Steps {
		allPassed = allPassed && step.State == "completed"
		status.CleanupCompleted = status.CleanupCompleted && step.ErrorCode != "backup_check_cleanup_failed"
		if ready := status.Observations[i].ReadyAt; ready.After(lastReady) {
			lastReady = ready
		}
		if step.Result == nil || step.Result.CapturedAt.IsZero() || step.Result.CapturedAt.After(status.StartedAt) {
			allCaptured = false
		} else if oldest.IsZero() || step.Result.CapturedAt.Before(oldest) {
			oldest = step.Result.CapturedAt
		}
	}
	if allCaptured {
		status.ActualRPOSeconds = backup.RecoverySeconds(oldest, status.StartedAt)
	}
	status.State, status.ErrorCode = "failed", "backup_check_failed"
	switch {
	case !status.CleanupCompleted:
		status.ErrorCode = "backup_check_cleanup_failed"
	case allPassed:
		status.State, status.ErrorCode = "completed", ""
		status.ActualRTOSeconds = backup.RecoverySeconds(status.StartedAt, lastReady)
	}
}

func equalExerciseSeconds(a, b *int64) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// Cleanup and a liveness failure may update the result. A participant may
// not replace the identity, capture time, address, or earlier health check
// that management used to authorize the next step.
func sameExerciseReceipt(provisional, final backup.ReplicaNetworkExerciseStep) bool {
	if provisional.State == final.State && provisional.ErrorCode == final.ErrorCode &&
		(provisional.Result == nil || provisional.Result.Report == nil) {
		return reflect.DeepEqual(provisional, final)
	}
	if provisional.Result == nil || provisional.Result.Report == nil || final.Result == nil || final.Result.Report == nil {
		return false
	}
	if final.State != provisional.State || final.ErrorCode != provisional.ErrorCode {
		if final.State != "failed" || (final.ErrorCode != "backup_check_cleanup_failed" &&
			(provisional.State != "completed" || final.ErrorCode != "backup_check_failed")) {
			return false
		}
	}
	normalized, report := *final.Result, *final.Result.Report
	report.CleanupCompleted = false
	report.ErrorCode = provisional.ErrorCode
	normalized.State, normalized.ErrorCode, normalized.Report = provisional.State, provisional.ErrorCode, &report
	final.State, final.ErrorCode, final.Result = provisional.State, provisional.ErrorCode, &normalized
	return reflect.DeepEqual(provisional, final)
}

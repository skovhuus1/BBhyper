package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

type relayTestOpen struct {
	id    string
	input backup.ReplicaExerciseParticipant
}

type relayTestAgent struct {
	first     bool
	captured  time.Time
	opens     chan relayTestOpen
	drop      atomic.Bool
	pause     chan struct{}
	pauseNext atomic.Bool
	stopProbe atomic.Bool
	probed    atomic.Int32
	frames    atomic.Int32
	starts    atomic.Int32
	completed atomic.Int32
}

var relayTestFrame = bytes.Repeat([]byte{0x2a}, 42)

func (node *relayTestAgent) dial(t *testing.T, _ context.Context, id string) (net.Conn, error) {
	t.Helper()
	control, worker := net.Pipe()
	go func() {
		defer worker.Close()
		if err := node.serve(worker, id); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("exercise participant fixture: %v", err)
		}
	}()
	return control, nil
}

func (node *relayTestAgent) serve(worker net.Conn, id string) error {
	_ = worker.SetDeadline(time.Now().Add(time.Minute))
	init, err := backup.ReadReplicaExerciseMessage(worker)
	if err != nil {
		return err
	}
	var input backup.ReplicaExerciseParticipant
	if init.Kind != backup.ExerciseInitialize || init.Decode(&input) != nil ||
		!input.Valid() || len(input.VMs) != 1 || len(input.RelaySegments) != 1 || input.RelaySegments[0] != "shared" {
		return backup.ErrExerciseProtocol
	}
	node.opens <- relayTestOpen{id: id, input: input}
	send := func(kind backup.ReplicaExerciseMessageKind, slot uint16) error {
		return backup.WriteReplicaExerciseMessage(worker, backup.ReplicaExerciseMessage{Kind: kind, Slot: slot})
	}
	writeJSON := func(kind backup.ReplicaExerciseMessageKind, value any) error {
		message, err := backup.ReplicaExerciseJSON(kind, 0, value)
		if err != nil {
			return err
		}
		return backup.WriteReplicaExerciseMessage(worker, message)
	}
	if err := send(backup.ExerciseReady, 0); err != nil {
		return err
	}
	vm := input.VMs[0]
	step := backup.ReplicaNetworkExerciseStep{VMID: vm.VMID, PointID: vm.PointID}
	frameSeen, started := false, false
	for {
		command, err := backup.ReadReplicaExerciseMessage(worker)
		if err != nil {
			return err
		}
		switch command.Kind {
		case backup.ExerciseHeartbeat:
			continue
		case backup.ExerciseEthernet:
			if node.first || command.Slot != 0 || !bytes.Equal(command.Data, relayTestFrame) {
				return fmt.Errorf("frame arrived at the wrong participant or segment")
			}
			frameSeen = true
			node.frames.Add(1)
		case backup.ExerciseStart:
			if command.Slot != 0 || started {
				return backup.ErrExerciseProtocol
			}
			started = true
			node.starts.Add(1)
			if node.drop.CompareAndSwap(true, false) {
				return nil
			}
			if node.pauseNext.CompareAndSwap(true, false) {
				select {
				case <-node.pause:
				case <-time.After(22 * time.Second):
					return fmt.Errorf("lease renewal was not observed")
				}
			}
			when := node.captured.Add(25 * time.Minute)
			if !node.first {
				when = node.captured.Add(-25 * time.Minute)
				for !frameSeen {
					frame, err := backup.ReadReplicaExerciseMessage(worker)
					if err != nil {
						return err
					}
					if frame.Kind == backup.ExerciseHeartbeat {
						continue
					}
					if frame.Kind != backup.ExerciseEthernet || frame.Slot != 0 || !bytes.Equal(frame.Data, relayTestFrame) {
						return fmt.Errorf("dependent guest did not receive the earlier guest's frame")
					}
					frameSeen = true
					node.frames.Add(1)
				}
			}
			report := &backup.RestoreReport{
				ID: compute.NewID(), TestVMID: compute.NewID(), RecoveryPointID: vm.PointID, ManifestSHA256: vm.ManifestSHA256,
				StartedAt: when, FinishedAt: when.Add(time.Second), ReadyAt: when.Add(time.Second),
				BackupCompleted: true, IntegrityVerified: true, BootVerified: true, GuestAgentVerified: true,
				RestoreTested: true, ApplicationHealthStatus: "not-run",
			}
			step.State, step.AddressVerified = "completed", true
			if vm.Application != "" {
				report.ApplicationHealthStatus = "passed"
			}
			if vm.Application == "/bin/false" {
				step.State, step.ErrorCode = "failed", "backup_check_application_failed"
				report.ReadyAt, report.ApplicationHealthStatus, report.ErrorCode = time.Time{}, "failed", step.ErrorCode
			}
			step.Result = &backup.ReplicaRestoreCheckStatus{
				RestoreCheckStatus: backup.RestoreCheckStatus{State: step.State, ErrorCode: step.ErrorCode, Report: report},
				CapturedAt:         node.captured, ActualRPOSeconds: backup.RecoverySeconds(node.captured, when),
				ActualRTOSeconds: backup.RecoverySeconds(when, report.ReadyAt),
			}
			if node.first && step.State == "completed" {
				if err := backup.WriteReplicaExerciseMessage(worker,
					backup.ReplicaExerciseMessage{Kind: backup.ExerciseEthernet, Data: relayTestFrame}); err != nil {
					return err
				}
			}
			if err := writeJSON(backup.ExerciseStep, step); err != nil {
				return err
			}
		case backup.ExerciseSkip:
			if command.Slot != 0 || started || node.first {
				return backup.ErrExerciseProtocol
			}
			started = true
			step.State, step.ErrorCode = "skipped", "vm_recovery_dependency_failed"
			if err := writeJSON(backup.ExerciseStep, step); err != nil {
				return err
			}
		case backup.ExerciseProbe:
			if command.Slot != 0 || step.State != "completed" {
				return backup.ErrExerciseProtocol
			}
			node.probed.Add(1)
			kind := backup.ExerciseRunning
			if node.stopProbe.CompareAndSwap(true, false) {
				kind = backup.ExerciseStopped
			}
			if err := send(kind, 0); err != nil {
				return err
			}
		case backup.ExerciseFinish:
			if !started {
				return backup.ErrExerciseProtocol
			}
			if step.Result != nil {
				step.Result.Report.CleanupCompleted = true
			}
			node.completed.Add(1)
			return writeJSON(backup.ExerciseFinished, backup.ReplicaExerciseParticipantResult{
				CleanupCompleted: true, Steps: []backup.ReplicaNetworkExerciseStep{step},
			})
		default:
			return backup.ErrExerciseProtocol
		}
	}
}

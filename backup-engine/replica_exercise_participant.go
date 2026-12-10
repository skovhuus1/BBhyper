package backup

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// Management connects each participant over the existing authenticated agent
// channel. Slot denotes a local VM or a relayed segment, depending on Kind.
type ReplicaExerciseMessage struct {
	Kind ReplicaExerciseMessageKind
	Slot uint16
	Data []byte
}

type ReplicaExerciseMessageKind uint8

const (
	ExerciseInitialize ReplicaExerciseMessageKind = iota + 1
	ExerciseReady
	ExerciseStart
	ExerciseSkip
	ExerciseStep
	ExerciseProbe
	ExerciseRunning
	ExerciseStopped
	ExerciseFinish
	ExerciseFinished
	ExerciseHeartbeat
	ExerciseEthernet
)

const (
	ExerciseLifetime       = 12 * time.Hour
	ExerciseHeartbeatEvery = 10 * time.Second
	ExercisePeerTimeout    = 4 * ExerciseHeartbeatEvery
	ExerciseMessageLimit   = ReplicaNetworkExerciseRecordLimit
)

var ErrExerciseProtocol = errors.New("invalid replica exercise message")

type ReplicaExerciseParticipant struct {
	ReplicaNetworkExerciseRequest
	RelaySegments []string `json:"relaySegments,omitempty"`
}

func (input ReplicaExerciseParticipant) Valid() bool {
	if !input.ReplicaNetworkExerciseRequest.Valid() || len(input.RelaySegments) > len(input.VMs) {
		return false
	}
	segments := make(map[string]bool)
	for _, vm := range input.VMs {
		// Global dependency order is enforced by management. Each participant
		// receives its own VMs in their original order.
		if len(vm.DependsOn) != 0 {
			return false
		}
		segments[vm.Segment] = true
	}
	for _, segment := range input.RelaySegments {
		if !segments[segment] {
			return false
		}
		delete(segments, segment)
	}
	return true
}

type ReplicaExerciseParticipantResult struct {
	CleanupCompleted bool                         `json:"cleanupCompleted"`
	Steps            []ReplicaNetworkExerciseStep `json:"steps"`
}

func (result ReplicaExerciseParticipantResult) Valid(input ReplicaExerciseParticipant) bool {
	if !input.Valid() || len(result.Steps) != len(input.VMs) {
		return false
	}
	cleanup := true
	for i, step := range result.Steps {
		if !step.ValidParticipantStep(input.VMs[i], true) {
			return false
		}
		cleanup = cleanup && step.ErrorCode != "backup_check_cleanup_failed"
	}
	return result.CleanupCompleted == cleanup
}

func (step ReplicaNetworkExerciseStep) ValidParticipantStep(vm ReplicaNetworkExerciseVM, finalized bool) bool {
	if step.VMID != vm.VMID || step.PointID != vm.PointID {
		return false
	}
	if step.State == "skipped" {
		return step.ErrorCode == "vm_recovery_dependency_failed" && step.Result == nil && !step.AddressVerified
	}
	if step.Result == nil || step.Result.State != step.State || step.Result.ErrorCode != step.ErrorCode {
		return false
	}
	result := *step.Result
	if result.Report == nil {
		return result.State == "failed" && RestoreCheckFailure(result.ErrorCode) && !step.AddressVerified &&
			result.ErrorCode != "backup_check_cleanup_failed" && result.CapturedAt.IsZero() &&
			result.ActualRPOSeconds == nil && result.ActualRTOSeconds == nil
	}
	report := *result.Report
	if report.TestVMID == vm.VMID || (step.State == "completed" && !step.AddressVerified) ||
		(step.AddressVerified && (!report.BootVerified || !report.GuestAgentVerified)) ||
		(finalized && report.CleanupCompleted != (step.ErrorCode != "backup_check_cleanup_failed")) ||
		(!finalized && (report.CleanupCompleted || step.ErrorCode == "backup_check_cleanup_failed")) {
		return false
	}
	// A provisional step reports readiness while its guest is still running.
	// The same receipt validation can be used after normalizing cleanup.
	if !finalized {
		report.CleanupCompleted = true
		result.Report = &report
	}
	return result.Valid(report.ID, vm.ReplicaRestoreCheckRequest)
}

func ReplicaExerciseJSON(kind ReplicaExerciseMessageKind, slot uint16, value any) (ReplicaExerciseMessage, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return ReplicaExerciseMessage{}, err
	}
	message := ReplicaExerciseMessage{Kind: kind, Slot: slot, Data: data}
	if !message.validSize(len(data)) {
		return ReplicaExerciseMessage{}, ErrExerciseProtocol
	}
	return message, nil
}

func (message ReplicaExerciseMessage) Decode(value any) error {
	decoder := json.NewDecoder(bytes.NewReader(message.Data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return fmt.Errorf("%w: %v", ErrExerciseProtocol, err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return ErrExerciseProtocol
	}
	return nil
}

func (message ReplicaExerciseMessage) validSize(size int) bool {
	switch message.Kind {
	case ExerciseInitialize, ExerciseFinished:
		return message.Slot == 0 && size > 0 && size <= ExerciseMessageLimit
	case ExerciseStep:
		return size > 0 && size <= ExerciseMessageLimit
	case ExerciseReady, ExerciseFinish, ExerciseHeartbeat:
		return message.Slot == 0 && size == 0
	case ExerciseStart, ExerciseSkip, ExerciseProbe, ExerciseRunning, ExerciseStopped:
		return size == 0
	case ExerciseEthernet:
		return size >= 14 && size <= 65536
	default:
		return false
	}
}

func ReadReplicaExerciseMessage(source io.Reader) (ReplicaExerciseMessage, error) {
	var header [7]byte
	if _, err := io.ReadFull(source, header[:]); err != nil {
		return ReplicaExerciseMessage{}, err
	}
	message := ReplicaExerciseMessage{Slot: binary.BigEndian.Uint16(header[4:6]), Kind: ReplicaExerciseMessageKind(header[6])}
	size := binary.BigEndian.Uint32(header[:4])
	if size > ExerciseMessageLimit || !message.validSize(int(size)) {
		return ReplicaExerciseMessage{}, ErrExerciseProtocol
	}
	if size != 0 {
		message.Data = make([]byte, size)
		if _, err := io.ReadFull(source, message.Data); err != nil {
			return ReplicaExerciseMessage{}, err
		}
	}
	return message, nil
}

// WriteReplicaExerciseMessage requires a single writer per stream.
func WriteReplicaExerciseMessage(destination io.Writer, message ReplicaExerciseMessage) error {
	if !message.validSize(len(message.Data)) {
		return ErrExerciseProtocol
	}
	var header [7]byte
	binary.BigEndian.PutUint32(header[:4], uint32(len(message.Data)))
	binary.BigEndian.PutUint16(header[4:6], message.Slot)
	header[6] = byte(message.Kind)
	if err := writeExerciseBytes(destination, header[:]); err != nil {
		return err
	}
	if len(message.Data) == 0 {
		return nil
	}
	return writeExerciseBytes(destination, message.Data)
}

func writeExerciseBytes(destination io.Writer, data []byte) error {
	n, err := destination.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

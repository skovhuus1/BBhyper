package jobs

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"virtualization-platform/backup-engine"
)

type exerciseParticipantDial func(context.Context, string, string, string) (net.Conn, error)

type exerciseRelayPort struct {
	host        *exerciseParticipant
	segmentSlot uint16
}

type exerciseParticipant struct {
	id        string
	input     backup.ReplicaExerciseParticipant
	positions []int
	conn      net.Conn
	control   chan backup.ReplicaExerciseMessage
	frames    chan backup.ReplicaExerciseMessage
	replies   chan backup.ReplicaExerciseMessage
	finishing atomic.Bool
}

type exerciseRelay struct {
	ctx       context.Context
	cancel    context.CancelCauseFunc
	hosts     []*exerciseParticipant
	positions []*exerciseParticipant
	slots     []uint16
	segments  map[string][]exerciseRelayPort
	workers   sync.WaitGroup
}

func newExerciseRelay(ctx context.Context, request preparedNetworkRecovery) *exerciseRelay {
	ctx, cancel := context.WithCancelCause(ctx)
	relay := &exerciseRelay{
		ctx: ctx, cancel: cancel, positions: make([]*exerciseParticipant, len(request.VMs)),
		slots: make([]uint16, len(request.VMs)), segments: make(map[string][]exerciseRelayPort),
	}
	hosts := make(map[string]*exerciseParticipant)
	segmentHosts := make(map[string]map[string]bool)
	for i, vm := range request.VMs {
		id := request.DestinationHosts[i]
		host := hosts[id]
		if host == nil {
			host = &exerciseParticipant{id: id, control: make(chan backup.ReplicaExerciseMessage),
				frames: make(chan backup.ReplicaExerciseMessage, 32), replies: make(chan backup.ReplicaExerciseMessage, 1)}
			hosts[id] = host
			relay.hosts = append(relay.hosts, host)
		}
		relay.positions[i], relay.slots[i] = host, uint16(len(host.positions))
		host.positions = append(host.positions, i)
		vm.DependsOn = nil
		host.input.VMs = append(host.input.VMs, vm)
		if segmentHosts[vm.Segment] == nil {
			segmentHosts[vm.Segment] = make(map[string]bool)
		}
		segmentHosts[vm.Segment][id] = true
	}
	for _, host := range relay.hosts {
		seen := make(map[string]bool)
		for _, vm := range host.input.VMs {
			if seen[vm.Segment] || len(segmentHosts[vm.Segment]) < 2 {
				continue
			}
			seen[vm.Segment] = true
			slot := uint16(len(host.input.RelaySegments))
			host.input.RelaySegments = append(host.input.RelaySegments, vm.Segment)
			relay.segments[vm.Segment] = append(relay.segments[vm.Segment], exerciseRelayPort{host: host, segmentSlot: slot})
		}
	}
	return relay
}

func (relay *exerciseRelay) open(dial exerciseParticipantDial, org, session string) error {
	for _, host := range relay.hosts {
		if !host.input.Valid() {
			return backup.ErrExerciseProtocol
		}
		conn, err := dial(relay.ctx, org, host.id, session)
		if err != nil {
			return fmt.Errorf("open exercise connection to %s: %w", host.id, err)
		}
		host.conn = conn
		relay.workers.Go(func() { relay.receive(host) })
		relay.workers.Go(func() { relay.transmit(host) })
		init, err := backup.ReplicaExerciseJSON(backup.ExerciseInitialize, 0, host.input)
		if err != nil {
			return err
		}
		if _, err := relay.exchange(host, init, backup.ExerciseReady); err != nil {
			return fmt.Errorf("initialize exercise participant %s: %w", host.id, err)
		}
	}
	return nil
}

func (relay *exerciseRelay) close() {
	relay.cancel(context.Canceled)
	var closed sync.WaitGroup
	for _, host := range relay.hosts {
		if host.conn != nil {
			closed.Go(func() { _ = host.conn.Close() })
		}
	}
	closed.Wait()
	relay.workers.Wait()
}

func (relay *exerciseRelay) receive(host *exerciseParticipant) {
	for relay.ctx.Err() == nil {
		_ = host.conn.SetReadDeadline(time.Now().Add(backup.ExercisePeerTimeout))
		message, err := backup.ReadReplicaExerciseMessage(host.conn)
		if err != nil {
			relay.cancel(fmt.Errorf("exercise participant %s: %w", host.id, err))
			return
		}
		switch message.Kind {
		case backup.ExerciseHeartbeat:
			continue
		case backup.ExerciseEthernet:
			if !relay.forward(host, message) {
				relay.cancel(backup.ErrExerciseProtocol)
				return
			}
		case backup.ExerciseReady, backup.ExerciseStep, backup.ExerciseRunning, backup.ExerciseStopped, backup.ExerciseFinished:
			if message.Kind == backup.ExerciseFinished && !host.finishing.Load() {
				relay.cancel(backup.ErrExerciseProtocol)
				return
			}
			select {
			case host.replies <- message:
			default:
				relay.cancel(backup.ErrExerciseProtocol)
				return
			}
			if message.Kind == backup.ExerciseFinished {
				return
			}
		default:
			relay.cancel(backup.ErrExerciseProtocol)
			return
		}
	}
}

func (relay *exerciseRelay) forward(source *exerciseParticipant, message backup.ReplicaExerciseMessage) bool {
	if int(message.Slot) >= len(source.input.RelaySegments) {
		return false
	}
	segment := source.input.RelaySegments[message.Slot]
	for _, port := range relay.segments[segment] {
		if port.host != source && !port.host.finishing.Load() {
			frame := message
			frame.Slot = port.segmentSlot
			select {
			case port.host.frames <- frame:
			default: // Guest traffic must not block other segments or control messages.
			}
		}
	}
	return true
}

func (relay *exerciseRelay) transmit(host *exerciseParticipant) {
	ticker := time.NewTicker(backup.ExerciseHeartbeatEvery)
	defer ticker.Stop()
	write := func(message backup.ReplicaExerciseMessage) bool {
		_ = host.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		err := backup.WriteReplicaExerciseMessage(host.conn, message)
		if err != nil && !host.finishing.Load() {
			relay.cancel(fmt.Errorf("send to exercise participant %s: %w", host.id, err))
		}
		return err == nil
	}
	for relay.ctx.Err() == nil {
		select {
		case control := <-host.control:
			if !write(control) {
				return
			}
			continue
		default:
		}
		select {
		case <-relay.ctx.Done():
			return
		case control := <-host.control:
			if !write(control) {
				return
			}
		case frame := <-host.frames:
			if !host.finishing.Load() && !write(frame) {
				return
			}
		case <-ticker.C:
			if !write(backup.ReplicaExerciseMessage{Kind: backup.ExerciseHeartbeat}) {
				return
			}
		}
	}
}

func (relay *exerciseRelay) send(host *exerciseParticipant, command backup.ReplicaExerciseMessage) error {
	if command.Kind == backup.ExerciseFinish {
		host.finishing.Store(true)
	}
	ctx, cancel := context.WithTimeout(relay.ctx, backup.ExercisePeerTimeout)
	defer cancel()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case host.control <- command:
		return nil
	}
}

func (relay *exerciseRelay) reply(host *exerciseParticipant, slot uint16, expected ...backup.ReplicaExerciseMessageKind) (backup.ReplicaExerciseMessage, error) {
	select {
	case <-relay.ctx.Done():
		return backup.ReplicaExerciseMessage{}, context.Cause(relay.ctx)
	case message := <-host.replies:
		if message.Slot != slot {
			return backup.ReplicaExerciseMessage{}, backup.ErrExerciseProtocol
		}
		for _, kind := range expected {
			if message.Kind == kind {
				return message, nil
			}
		}
		return backup.ReplicaExerciseMessage{}, backup.ErrExerciseProtocol
	}
}

func (relay *exerciseRelay) exchange(host *exerciseParticipant, command backup.ReplicaExerciseMessage, expected ...backup.ReplicaExerciseMessageKind) (backup.ReplicaExerciseMessage, error) {
	if err := relay.send(host, command); err != nil {
		return backup.ReplicaExerciseMessage{}, err
	}
	return relay.reply(host, command.Slot, expected...)
}

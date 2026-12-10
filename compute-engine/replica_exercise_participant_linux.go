package compute

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"virtualization-platform/backup-engine"
)

const replicaExerciseParticipantPrefix = "bbh-exercise-peer-"
const replicaExerciseConnectTimeout = 12 * time.Second
const replicaExerciseParticipantProgram = "/usr/lib/bbhyper/bbhyper-compute"

func VMReplicaExerciseParticipantReady() bool {
	return VMReplicaNetworkExerciseReady() && runtimeFile(replicaExerciseParticipantProgram) == nil &&
		runtimeFile("/usr/bin/systemd-run") == nil
}

func OpenReplicaExerciseParticipant(ctx context.Context, id string) (net.Conn, error) {
	if !ValidID(id) {
		return nil, ErrBackupJobConflict
	}
	if !VMReplicaExerciseParticipantReady() {
		return nil, ErrBackupJobUnavailable
	}
	name := replicaExerciseParticipantPrefix + id
	dispatch := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--no-ask-password", "--no-block",
		"--expand-environment=no", "--collect", "--unit="+name+".service",
		"--property=Type=exec", "--property=UMask=0077", "--property=TimeoutStopSec=15s", "--property=KillMode=mixed",
		"--property=RuntimeMaxSec="+backup.ExerciseLifetime.String(),
		"--property=RuntimeDirectory="+name, "--property=RuntimeDirectoryMode=0700",
		"--property=StateDirectory=bbhyper/backup-node", "--property=StateDirectoryMode=0700",
		"--property=ProtectSystem=full", "--property=ProtectHome=yes", "--property=PrivateNetwork=yes",
		"--property=NoNewPrivileges=yes", "--", replicaExerciseParticipantProgram, "replica-exercise-participant", id)
	if output, err := dispatch.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("start replica exercise participant: %w: %s", err, output)
	}
	ctx, cancel := context.WithTimeout(ctx, replicaExerciseConnectTimeout)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	var dialer net.Dialer
	for {
		conn, err := dialer.DialContext(ctx, "unix", filepath.Join("/run", name, "control.sock"))
		if err == nil {
			return conn, nil
		}
		select {
		case <-ctx.Done():
			// The listening worker also times out if the dispatch reply was lost.
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func RunReplicaExerciseParticipant(ctx context.Context, id string) error {
	if !ValidID(id) || os.Geteuid() != 0 {
		return ErrBackupJobConflict
	}
	runtime := filepath.Join("/run", replicaExerciseParticipantPrefix+id)
	if !VMReplicaExerciseParticipantReady() || !trustedImportDir(runtime) {
		return ErrBackupJobUnavailable
	}
	socket := filepath.Join(runtime, "control.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return err
	}
	defer listener.Close()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	_ = listener.SetDeadline(time.Now().Add(replicaExerciseConnectTimeout))
	conn, err := listener.AcceptUnix()
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = listener.Close()
	if _, err := rootDiskPeer(conn); err != nil {
		return err
	}
	return serveReplicaExerciseParticipant(ctx, id, runtime, conn)
}

func serveReplicaExerciseParticipant(ctx context.Context, id, runtime string, conn net.Conn) error {
	ctx, cancel := context.WithTimeout(ctx, backup.ExerciseLifetime)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := conn.SetReadDeadline(time.Now().Add(replicaExerciseConnectTimeout)); err != nil {
		return err
	}
	first, err := backup.ReadReplicaExerciseMessage(conn)
	if err != nil {
		return err
	}
	var input backup.ReplicaExerciseParticipant
	if first.Kind != backup.ExerciseInitialize || first.Decode(&input) != nil || !input.Valid() {
		return backup.ErrExerciseProtocol
	}
	host, err := lockRestoreCheckDirectory(replicaExerciseHostLock)
	if err != nil {
		return err
	}
	defer host.Close()
	lease, err := backup.BeginNativeDataTransfer()
	if err != nil {
		return err
	}
	defer lease.Close()
	directories, locks, err := lockReplicaExerciseStores(ctx, input.ReplicaNetworkExerciseRequest)
	if err != nil {
		return err
	}
	defer func() {
		for _, lock := range locks {
			lock.Close()
		}
	}()

	session := newReplicaExerciseParticipantSession(ctx, conn, len(input.RelaySegments))
	defer session.close()
	networks, err := session.attachNetworks(runtime, input)
	if err != nil {
		return err
	}
	session.workers.Go(session.receive)
	session.workers.Go(session.transmit)
	if err := session.send(backup.ReplicaExerciseMessage{Kind: backup.ExerciseReady}); err != nil {
		return err
	}
	return session.exercise(id, runtime, input, directories, networks)
}

type replicaExerciseParticipantSession struct {
	ctx      context.Context
	cancel   context.CancelCauseFunc
	conn     net.Conn
	commands chan backup.ReplicaExerciseMessage
	control  chan replicaExerciseDelivery
	ethernet chan backup.ReplicaExerciseMessage
	segments map[string]*recoveryExerciseSegment
	relays   []chan []byte
	workers  sync.WaitGroup
}

type replicaExerciseDelivery struct {
	message backup.ReplicaExerciseMessage
	done    chan error
}

func newReplicaExerciseParticipantSession(ctx context.Context, conn net.Conn, relays int) *replicaExerciseParticipantSession {
	ctx, cancel := context.WithCancelCause(ctx)
	return &replicaExerciseParticipantSession{
		ctx: ctx, cancel: cancel, conn: conn, commands: make(chan backup.ReplicaExerciseMessage, 4),
		control: make(chan replicaExerciseDelivery), ethernet: make(chan backup.ReplicaExerciseMessage, 64),
		segments: make(map[string]*recoveryExerciseSegment), relays: make([]chan []byte, relays),
	}
}

func (session *replicaExerciseParticipantSession) close() {
	session.cancel(context.Canceled)
	_ = session.conn.Close()
	for _, segment := range session.segments {
		segment.Close()
	}
	session.workers.Wait()
}

func (session *replicaExerciseParticipantSession) attachNetworks(runtime string, input backup.ReplicaExerciseParticipant) (map[string]string, error) {
	ports := make(map[string]int, len(input.VMs))
	for _, vm := range input.VMs {
		ports[vm.Segment]++
	}
	for _, name := range input.RelaySegments {
		ports[name]++
	}
	directories := make(map[string]string, len(ports))
	for name, limit := range ports {
		path := filepath.Join(runtime, fmt.Sprintf("net%d", len(directories)))
		segment, err := newRecoveryExerciseSegment(path, limit)
		if err != nil {
			return nil, err
		}
		session.segments[name], directories[name] = segment, path
	}
	for slot, name := range input.RelaySegments {
		switchPort, link := net.Pipe()
		if !session.segments[name].attach(switchPort) {
			switchPort.Close()
			link.Close()
			return nil, ErrBackupJobUnavailable
		}
		queue := make(chan []byte, 8)
		session.relays[slot] = queue
		session.workers.Go(func() { session.readRelay(uint16(slot), link) })
		session.workers.Go(func() { session.writeRelay(queue, link) })
	}
	return directories, nil
}

func (session *replicaExerciseParticipantSession) readRelay(slot uint16, conn net.Conn) {
	defer conn.Close()
	var header [4]byte
	for {
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			session.cancel(err)
			return
		}
		frame, err := readRecoveryExerciseEthernet(conn, header[:])
		if err != nil {
			session.cancel(err)
			return
		}
		select {
		case session.ethernet <- backup.ReplicaExerciseMessage{Kind: backup.ExerciseEthernet, Slot: slot, Data: frame[4:]}:
		default: // Guest traffic cannot block control messages or other ports.
		}
	}
}

func (session *replicaExerciseParticipantSession) writeRelay(queue <-chan []byte, conn net.Conn) {
	defer conn.Close()
	for {
		select {
		case <-session.ctx.Done():
			return
		case frame := <-queue:
			_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if err := writeRecoveryExerciseEthernet(conn, frame); err != nil {
				session.cancel(err)
				return
			}
		}
	}
}

func (session *replicaExerciseParticipantSession) receive() {
	for session.ctx.Err() == nil {
		_ = session.conn.SetReadDeadline(time.Now().Add(backup.ExercisePeerTimeout))
		message, err := backup.ReadReplicaExerciseMessage(session.conn)
		if err != nil {
			session.cancel(err)
			return
		}
		switch message.Kind {
		case backup.ExerciseHeartbeat:
			continue
		case backup.ExerciseEthernet:
			if int(message.Slot) >= len(session.relays) {
				session.cancel(backup.ErrExerciseProtocol)
				return
			}
			select {
			case session.relays[message.Slot] <- message.Data:
			default: // A congested switch port drops guest frames.
			}
		case backup.ExerciseStart, backup.ExerciseSkip, backup.ExerciseProbe, backup.ExerciseFinish:
			select {
			case session.commands <- message:
			default:
				session.cancel(backup.ErrExerciseProtocol)
				return
			}
		default:
			session.cancel(backup.ErrExerciseProtocol)
			return
		}
	}
}

func (session *replicaExerciseParticipantSession) transmit() {
	ticker := time.NewTicker(backup.ExerciseHeartbeatEvery)
	defer ticker.Stop()
	for session.ctx.Err() == nil {
		// Prefer a waiting control reply over a buffered guest frame.
		select {
		case delivery := <-session.control:
			if !session.deliver(delivery) {
				return
			}
			continue
		default:
		}
		select {
		case <-session.ctx.Done():
			return
		case delivery := <-session.control:
			if !session.deliver(delivery) {
				return
			}
		case frame := <-session.ethernet:
			if session.write(frame) != nil {
				return
			}
		case <-ticker.C:
			if session.write(backup.ReplicaExerciseMessage{Kind: backup.ExerciseHeartbeat}) != nil {
				return
			}
		}
	}
}

func (session *replicaExerciseParticipantSession) write(message backup.ReplicaExerciseMessage) error {
	_ = session.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	err := backup.WriteReplicaExerciseMessage(session.conn, message)
	if err != nil {
		session.cancel(err)
	}
	return err
}

func (session *replicaExerciseParticipantSession) deliver(delivery replicaExerciseDelivery) bool {
	err := session.write(delivery.message)
	delivery.done <- err
	return err == nil
}

func (session *replicaExerciseParticipantSession) send(message backup.ReplicaExerciseMessage) error {
	delivery := replicaExerciseDelivery{message: message, done: make(chan error, 1)}
	select {
	case session.control <- delivery:
	case <-session.ctx.Done():
		return context.Cause(session.ctx)
	}
	select {
	case err := <-delivery.done:
		return err
	case <-session.ctx.Done():
		return context.Cause(session.ctx)
	}
}

func (session *replicaExerciseParticipantSession) exercise(id, runtime string, input backup.ReplicaExerciseParticipant, stores, segments map[string]string) error {
	status := backup.ReplicaNetworkExerciseStatus{
		State: "failed", StartedAt: time.Now().UTC(), CleanupCompleted: true,
		Steps: make([]backup.ReplicaNetworkExerciseStep, len(input.VMs)),
	}
	guests := make([]replicaExerciseVM, len(input.VMs))
	finished := false
	defer func() {
		if finished {
			return
		}
		cleanup := finishReplicaNetworkExercise(session.ctx, status, guests)
		if !cleanup.CleanupCompleted {
			fmt.Fprintln(os.Stderr, "replica exercise participant could not remove a test workspace")
		}
	}()
	position := 0
	for {
		var command backup.ReplicaExerciseMessage
		select {
		case <-session.ctx.Done():
			return context.Cause(session.ctx)
		case command = <-session.commands:
		}
		switch command.Kind {
		case backup.ExerciseFinish:
			if position != len(input.VMs) {
				return backup.ErrExerciseProtocol
			}
			result := finishReplicaNetworkExercise(session.ctx, status, guests)
			finished = true
			report := backup.ReplicaExerciseParticipantResult{CleanupCompleted: result.CleanupCompleted, Steps: result.Steps}
			if !report.Valid(input) {
				return backup.ErrExerciseProtocol
			}
			message, err := backup.ReplicaExerciseJSON(backup.ExerciseFinished, 0, report)
			if err != nil {
				return err
			}
			return session.send(message)
		case backup.ExerciseProbe:
			slot := int(command.Slot)
			if slot >= position {
				return backup.ErrExerciseProtocol
			}
			state := backup.ExerciseStopped
			if guests[slot].guest != nil && guests[slot].guest.running(session.ctx) {
				state = backup.ExerciseRunning
			}
			if err := session.send(backup.ReplicaExerciseMessage{Kind: state, Slot: command.Slot}); err != nil {
				return err
			}
		case backup.ExerciseStart, backup.ExerciseSkip:
			if int(command.Slot) != position || position >= len(input.VMs) {
				return backup.ErrExerciseProtocol
			}
			vm := input.VMs[position]
			step := backup.ReplicaNetworkExerciseStep{VMID: vm.VMID, PointID: vm.PointID}
			if command.Kind == backup.ExerciseSkip {
				step.State, step.ErrorCode = "skipped", "vm_recovery_dependency_failed"
			} else {
				work := filepath.Join(stores[vm.StoreID], fmt.Sprintf("run-%s-%d", id, position))
				node := filepath.Join(runtime, fmt.Sprintf("guest%d", position))
				step, guests[position] = startReplicaNetworkStep(session.ctx, vm, work, node, segments[vm.Segment])
			}
			if !step.ValidParticipantStep(vm, false) {
				return backup.ErrExerciseProtocol
			}
			status.Steps[position] = step
			position++
			message, err := backup.ReplicaExerciseJSON(backup.ExerciseStep, command.Slot, step)
			if err != nil {
				return err
			}
			if err := session.send(message); err != nil {
				return err
			}
		default:
			return errors.New("unexpected replica exercise participant command")
		}
	}
}

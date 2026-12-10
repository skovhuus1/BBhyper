package compute

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/network-engine"
)

func TestNativeReplicaExerciseParticipant(t *testing.T) {
	fixture := os.Getenv("BBHYPER_TEST_RESTORE_GUEST")
	if os.Getenv("BBHYPER_TEST_CHECK_BACKUP_DISPOSABLE") != "1" || fixture == "" || os.Geteuid() != 0 {
		t.Skip("requires a disposable BBHyper node with KVM, a loop device and a restore guest")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	store, mount := nativeExerciseStore(t, ctx)
	vm, point := createExerciseReplica(t, ctx, store, fixture, "192.0.2.21/24")
	vm.TimeoutSeconds = 95
	input := backup.ReplicaExerciseParticipant{
		ReplicaNetworkExerciseRequest: backup.ReplicaNetworkExerciseRequest{VMs: []backup.ReplicaNetworkExerciseVM{vm}},
		RelaySegments:                 []string{vm.Segment},
	}
	guestMAC, err := net.ParseMAC(network.MAC(vm.VMID))
	if err != nil {
		t.Fatal(err)
	}

	for _, action := range []string{"finish", "disconnect"} {
		t.Run(action, func(t *testing.T) {
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			id := NewID()
			runtime := filepath.Join("/run", replicaExerciseParticipantPrefix+id)
			must(os.Mkdir(runtime, 0700))
			t.Cleanup(func() { _ = os.RemoveAll(runtime) })
			controller, endpoint := net.Pipe()
			done := make(chan error, 1)
			go func() {
				err := serveReplicaExerciseParticipant(ctx, id, runtime, endpoint)
				_ = endpoint.Close()
				done <- err
			}()
			t.Cleanup(func() {
				_ = controller.Close()
				_ = endpoint.Close()
				select {
				case <-done:
				case <-time.After(15 * time.Second):
					t.Error("exercise worker did not exit")
				}
			})
			deadline, _ := ctx.Deadline()
			must(controller.SetDeadline(deadline))
			var writer sync.Mutex
			send := func(message backup.ReplicaExerciseMessage) error {
				writer.Lock()
				defer writer.Unlock()
				return backup.WriteReplicaExerciseMessage(controller, message)
			}
			init, err := backup.ReplicaExerciseJSON(backup.ExerciseInitialize, 0, input)
			must(err)
			must(send(init))
			read := func(want backup.ReplicaExerciseMessageKind) backup.ReplicaExerciseMessage {
				t.Helper()
				for {
					message, err := backup.ReadReplicaExerciseMessage(controller)
					must(err)
					switch message.Kind {
					case want:
						return message
					case backup.ExerciseHeartbeat, backup.ExerciseEthernet:
						continue
					default:
						t.Fatalf("unexpected participant message %v, want %v", message.Kind, want)
					}
				}
			}
			read(backup.ExerciseReady)
			stopped := make(chan struct{})
			stop := make(chan struct{})
			go func() {
				defer close(stopped)
				ticker := time.NewTicker(backup.ExerciseHeartbeatEvery)
				defer ticker.Stop()
				for {
					select {
					case <-stop:
						return
					case <-ticker.C:
						if send(backup.ReplicaExerciseMessage{Kind: backup.ExerciseHeartbeat}) != nil {
							return
						}
					}
				}
			}()
			defer func() {
				close(stop)
				_ = controller.Close()
				<-stopped
			}()

			must(send(backup.ReplicaExerciseMessage{Kind: backup.ExerciseStart}))
			step := read(backup.ExerciseStep)
			var provisional backup.ReplicaNetworkExerciseStep
			must(step.Decode(&provisional))
			if step.Slot != 0 || !provisional.ValidParticipantStep(vm, false) || provisional.State != "completed" {
				t.Fatalf("guest did not come up on its mapped address: %+v", provisional)
			}
			must(send(backup.ReplicaExerciseMessage{Kind: backup.ExerciseProbe}))
			read(backup.ExerciseRunning)

			if action == "finish" {
				must(send(backup.ReplicaExerciseMessage{Kind: backup.ExerciseEthernet, Data: exerciseARPRequest()}))
				for {
					message := read(backup.ExerciseEthernet)
					frame := message.Data
					if message.Slot != 0 {
						t.Fatalf("a frame came from an unbound segment %d", message.Slot)
					}
					if len(frame) >= 42 && binary.BigEndian.Uint16(frame[12:14]) == 0x0806 &&
						binary.BigEndian.Uint16(frame[20:22]) == 2 && bytes.Equal(frame[6:12], guestMAC) &&
						bytes.Equal(frame[28:32], []byte{192, 0, 2, 21}) && bytes.Equal(frame[38:42], []byte{192, 0, 2, 55}) {
						break
					}
				}
				must(send(backup.ReplicaExerciseMessage{Kind: backup.ExerciseFinish}))
				var final backup.ReplicaExerciseParticipantResult
				must(read(backup.ExerciseFinished).Decode(&final))
				if !final.Valid(input) || !final.CleanupCompleted || final.Steps[0].State != "completed" {
					t.Fatalf("invalid cleanup receipt: %+v", final)
				}
			} else {
				must(controller.Close())
			}
			select {
			case err := <-done:
				if action == "finish" && err != nil || action == "disconnect" && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
					t.Fatalf("participant exited unexpectedly: %v", err)
				}
				done <- err // Allow the deferred cleanup to join the same worker.
			case <-time.After(15 * time.Second):
				t.Fatal("participant did not stop after the exercise")
			}
			paths, err := filepath.Glob(filepath.Join(mount, ".bbhyper-replica-exercises", "run-*"))
			must(err)
			if len(paths) != 0 {
				t.Fatalf("participant leaked workspaces: %v", paths)
			}
			must(point.Verify(ctx))
		})
	}
}

func exerciseARPRequest() []byte {
	frame := make([]byte, 42)
	copy(frame[:6], bytes.Repeat([]byte{0xff}, 6))
	source := []byte{2, 0, 0, 0, 0, 55}
	copy(frame[6:12], source)
	copy(frame[12:22], []byte{0x08, 0x06, 0, 1, 0x08, 0, 6, 4, 0, 1})
	copy(frame[22:28], source)
	copy(frame[28:32], []byte{192, 0, 2, 55})
	copy(frame[38:42], []byte{192, 0, 2, 21})
	return frame
}

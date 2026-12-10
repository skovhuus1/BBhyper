package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
)

func TestReplicaExerciseParticipantStream(t *testing.T) {
	const id = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	const exercise = "1710f370-d185-4d7e-84db-ec4565b14c62"
	const token = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	transport, worker := net.Pipe()
	defer transport.Close()
	defer worker.Close()
	dials := make(chan string, 2)
	handler, err := Handler(token, id, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		ReplicaExerciseStream: func(_ context.Context, requested string) (net.Conn, error) {
			dials <- requested
			return transport, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	server, trust, cert := startTestAgent(t, handler)
	client, err := NewClient(server.URL, token, trust, cert)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	withoutCert, err := NewClient(server.URL, token, trust, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer withoutCert.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if conn, err := withoutCert.OpenReplicaExerciseParticipant(ctx, id, exercise); err == nil {
		conn.Close()
		t.Fatal("an unauthenticated controller reached the worker")
	}
	checkHTTPError := func(host string, status int) {
		t.Helper()
		conn, err := client.OpenReplicaExerciseParticipant(ctx, host, exercise)
		if err == nil {
			conn.Close()
		}
		var failure *HTTPError
		if !errors.As(err, &failure) || failure.Status != status {
			t.Fatalf("want HTTP status %d, got %v", status, err)
		}
	}
	checkHTTPError(exercise, http.StatusPreconditionFailed)
	stream, err := client.OpenReplicaExerciseParticipant(ctx, id, exercise)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	select {
	case requested := <-dials:
		if requested != exercise {
			t.Fatalf("worker received %s, expected %s", requested, exercise)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	checkHTTPError(id, http.StatusConflict)

	deadline, _ := ctx.Deadline()
	_ = stream.SetDeadline(deadline)
	_ = worker.SetDeadline(deadline)
	input := backup.ReplicaExerciseMessage{Kind: backup.ExerciseProbe, Slot: 2}
	if err := backup.WriteReplicaExerciseMessage(stream, input); err != nil {
		t.Fatal(err)
	}
	if message, err := backup.ReadReplicaExerciseMessage(worker); err != nil ||
		message.Kind != input.Kind || message.Slot != input.Slot {
		t.Fatalf("worker did not receive the request: %+v, %v", message, err)
	}
	// A maximum-size frame spans multiple WebSocket messages through the proxy.
	frame := bytes.Repeat([]byte{0xab}, 65536)
	output := backup.ReplicaExerciseMessage{Kind: backup.ExerciseEthernet, Slot: 1, Data: frame}
	sent := make(chan error, 1)
	go func() { sent <- backup.WriteReplicaExerciseMessage(worker, output) }()
	message, err := backup.ReadReplicaExerciseMessage(stream)
	if err != nil || message.Kind != output.Kind || message.Slot != output.Slot || !bytes.Equal(message.Data, frame) {
		t.Fatalf("the frame did not survive the proxy: kind=%v, slot=%v, bytes=%d, error=%v", message.Kind, message.Slot, len(message.Data), err)
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	_ = stream.Close()
	if _, err := worker.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("disconnect left the worker connected: %v", err)
	}
}

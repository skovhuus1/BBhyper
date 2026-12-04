package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"virtualization-platform/compute-engine"
)

func TestFilesystemSnapshotTransportBindsJobAndHost(t *testing.T) {
	node, operation := compute.NewID(), compute.NewID()
	input := compute.FilesystemSnapshotRequest{VMID: compute.NewID(), PlanID: compute.NewID(), Revision: strings.Repeat("a", 64), Keep: 3}
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{26}, 32))
	var calls atomic.Int32
	handler, err := Handler(token, node, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		FilesystemSnapshot: func(_ context.Context, id string, request compute.FilesystemSnapshotRequest) (compute.FilesystemSnapshotStatus, error) {
			if id != operation || request != input {
				t.Error("the agent received an unexpected snapshot operation")
			}
			call := calls.Add(1)
			if call == 1 {
				return compute.FilesystemSnapshotStatus{State: "pending"}, nil
			}
			receipt := compute.FilesystemSnapshotReceipt{FilesystemSnapshotRequest: request, OperationID: id, Snapshot: "bbh-" + id}
			if call == 3 {
				receipt.PlanID = compute.NewID()
			}
			return compute.FilesystemSnapshotStatus{State: "completed", Receipt: &receipt}, nil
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
	if status, err := client.FilesystemSnapshot(t.Context(), node, operation, input); err != nil || status.State != "pending" {
		t.Fatalf("submit snapshot: %+v, %v", status, err)
	}
	if status, err := client.FilesystemSnapshot(t.Context(), node, operation, input); err != nil || status.State != "completed" {
		t.Fatalf("get snapshot receipt: %+v, %v", status, err)
	}
	if _, err := client.FilesystemSnapshot(t.Context(), node, operation, input); !errors.Is(err, ErrProtocol) {
		t.Fatalf("receipt for another plan was accepted: %v", err)
	}
	var rejected VMError
	if _, err := client.FilesystemSnapshot(t.Context(), compute.NewID(), operation, input); !errors.As(err, &rejected) || rejected.Code != "host_identity" {
		t.Fatalf("wrong host was accepted: %v", err)
	}
	invalid := input
	invalid.Keep = 0
	if _, err := client.FilesystemSnapshot(t.Context(), node, operation, invalid); !errors.Is(err, ErrProtocol) {
		t.Fatalf("invalid retention policy was accepted: %v", err)
	}
	unauthenticated, err := NewClient(server.URL, token, trust, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer unauthenticated.Close()
	if _, err := unauthenticated.FilesystemSnapshot(t.Context(), node, operation, input); err == nil || calls.Load() != 3 {
		t.Fatalf("request without mTLS reached the rotation handler: %v", err)
	}
}

func TestFilesystemSnapshotRestoreBindsDestinationAndGeneration(t *testing.T) {
	node := compute.NewID()
	input := compute.FilesystemSnapshotRestoreRequest{SourceVMID: compute.NewID(), SourceRevision: strings.Repeat("d", 64),
		GenerationID: compute.NewID(), VMID: compute.NewID(), Name: "Recovered VM"}
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{27}, 32))
	var calls atomic.Int32
	handler, err := Handler(token, node, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		SnapshotRestore: func(_ context.Context, id string, request compute.FilesystemSnapshotRestoreRequest) (compute.FilesystemSnapshotRestoreStatus, error) {
			if id != input.VMID || request != input {
				t.Error("the agent received an unexpected snapshot restore request")
			}
			call := calls.Add(1)
			if call == 1 {
				return compute.FilesystemSnapshotRestoreStatus{State: "pending"}, nil
			}
			receipt := compute.FilesystemSnapshotRestoreReceipt{FilesystemSnapshotRestoreRequest: request, VirtualBytes: 1 << 30}
			if call == 3 {
				receipt.GenerationID = compute.NewID()
			}
			return compute.FilesystemSnapshotRestoreStatus{State: "completed", Receipt: &receipt}, nil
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
	if status, err := client.RestoreFilesystemSnapshot(t.Context(), node, input); err != nil || status.State != "pending" {
		t.Fatalf("submit snapshot restore: %+v, %v", status, err)
	}
	if status, err := client.RestoreFilesystemSnapshot(t.Context(), node, input); err != nil || status.State != "completed" {
		t.Fatalf("get snapshot restore receipt: %+v, %v", status, err)
	}
	if _, err := client.RestoreFilesystemSnapshot(t.Context(), node, input); !errors.Is(err, ErrProtocol) {
		t.Fatalf("receipt for another generation was accepted: %v", err)
	}
	var rejected VMError
	if _, err := client.RestoreFilesystemSnapshot(t.Context(), compute.NewID(), input); !errors.As(err, &rejected) || rejected.Code != "host_identity" {
		t.Fatalf("wrong host was accepted: %v", err)
	}
	var result compute.FilesystemSnapshotRestoreStatus
	if err := client.jsonOperation(t.Context(), node, "/v1/filesystem-snapshot-restores/"+compute.NewID(), input, &result); !errors.As(err, &rejected) || rejected.Code != "snapshot_restore_conflict" {
		t.Fatalf("mismatched destination was accepted: %v", err)
	}
	unauthenticated, err := NewClient(server.URL, token, trust, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer unauthenticated.Close()
	if _, err := unauthenticated.RestoreFilesystemSnapshot(t.Context(), node, input); err == nil || calls.Load() != 3 {
		t.Fatalf("request without mTLS reached the restore handler: %v", err)
	}
}

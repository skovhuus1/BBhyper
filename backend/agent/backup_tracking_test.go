package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"virtualization-platform/compute-engine"
)

func TestVMBackupTrackingRequiresIdentity(t *testing.T) {
	host, vm, disk := compute.NewID(), compute.NewID(), compute.NewID()
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{25}, 32))
	handler, err := Handler(token, host, nil, nil, nil, nil, nil, nil, nil, nil,
		NativeOperations{VMBackupTracking: func(_ context.Context, id string, _ struct{}) (compute.BackupTrackingReport, error) {
			if id != vm {
				return compute.BackupTrackingReport{}, VMError{"vm_not_found"}
			}
			return compute.BackupTrackingReport{VMID: vm, State: compute.BackupTrackingActive,
				ConfigurationRevision: strings.Repeat("a", 64),
				DataDisks:             []compute.DataDiskBackupTracking{{DiskID: disk, State: compute.BackupTrackingFullCopy}}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	server, trust, identity := startTestAgent(t, handler)
	client, err := NewClient(server.URL, token, trust, identity)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	report, err := client.VMBackupTracking(t.Context(), host, vm)
	if err != nil || !report.Valid(vm) || report.State != compute.BackupTrackingActive ||
		len(report.DataDisks) != 1 || report.DataDisks[0] != (compute.DataDiskBackupTracking{DiskID: disk, State: compute.BackupTrackingFullCopy}) {
		t.Fatalf("backup tracking over mTLS: %+v, %v", report, err)
	}
	var failure VMError
	if _, err := client.VMBackupTracking(t.Context(), compute.NewID(), vm); !errors.As(err, &failure) || failure.Code != "host_identity" {
		t.Fatalf("different host identity returned %v", err)
	}
	if _, err := client.VMBackupTracking(t.Context(), host, compute.NewID()); !errors.As(err, &failure) || failure.Code != "vm_not_found" {
		t.Fatalf("unexpected VM identity returned %v", err)
	}
	anonymous, err := NewClient(server.URL, token, trust, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer anonymous.Close()
	if _, err := anonymous.VMBackupTracking(t.Context(), host, vm); err == nil {
		t.Fatal("a token alone granted access to backup tracking")
	}
}

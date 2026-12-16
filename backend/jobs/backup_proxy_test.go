package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
)

func TestBackupProxyReconciliation(t *testing.T) {
	input := backup.CopyRequest{VerificationRequest: backup.VerificationRequest{
		RepositoryID: "8058ee4f-c15e-4e31-b73c-d2b63cdfc282", PointID: "83f1171b-919e-4656-8a8b-e9f0e005e3a9", ManifestSHA256: strings.Repeat("a", 64)},
		DestinationRepositoryID: "dbb0a23f-0c1a-416e-b7f9-66e01e1fb068"}
	raw, err := json.Marshal(input)
	if err != nil || !input.Valid() {
		t.Fatal("invalid fixture", err)
	}
	started := time.Now()
	job := Job{ID: "fff177ba-0745-4052-9503-25802969869b", HostID: "host", OrganizationID: "org", StartedAt: &started, Request: raw}
	var failure error
	status := backup.CopyStatus{State: "pending"}
	s := Service{copyBackup: func(_ context.Context, org, host, id string, request backup.CopyRequest) (backup.CopyStatus, error) {
		if org != job.OrganizationID || host != job.HostID || id != job.ID || request != input {
			t.Fatal("changed dispatch")
		}
		return status, failure
	}}
	pending := func() {
		t.Helper()
		var wait hostJobPending
		if _, err := s.runBackupCopy(t.Context(), job); !errors.As(err, &wait) || wait.phase != backupCopyOnHost {
			t.Fatalf("expected pending journal: %v", err)
		}
	}
	failure = &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("offline")}
	if _, err := s.runBackupCopy(t.Context(), job); err != failure {
		t.Fatal("unconfirmed dispatch treated as acknowledged")
	}
	failure = nil
	pending()
	job.Phase = backupCopyOnHost
	failure = &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("offline")}
	for range 6 {
		pending()
	}
	failure = agent.ErrProtocol
	if _, err := s.runBackupCopy(t.Context(), job); err != failure {
		t.Fatal("protocol error hidden")
	}
	failure = context.DeadlineExceeded
	started = time.Now().Add(-13 * time.Hour)
	var vm agent.VMError
	if _, err := s.runBackupCopy(t.Context(), job); !errors.As(err, &vm) || vm.Code != "backup_copy_unknown" {
		t.Fatalf("unbounded retry: %v", err)
	}
	failure = nil
	status = backup.CopyStatus{State: "completed", Receipt: &backup.CopyReceipt{CopyRequest: input, CopiedAt: time.Now(), Files: 1, StoredBytes: 32}}
	if got, err := s.runBackupCopy(t.Context(), job); err != nil || got != status.Receipt {
		t.Fatalf("lost journal receipt: %v", err)
	}
	status.Receipt.ManifestSHA256 = strings.Repeat("b", 64)
	if _, err := s.runBackupCopy(t.Context(), job); !errors.Is(err, agent.ErrProtocol) {
		t.Fatal("accepted wrong manifest")
	}
}

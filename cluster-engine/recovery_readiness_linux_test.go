//go:build linux

package cluster

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func testNativeRecoveryReadiness(t *testing.T, ctx context.Context, store *OwnershipStore, current RecoveryActivation) {
	t.Helper()
	clusterID := current.Claim.VM.ClusterID
	checkState := func(want string) RecoveryVMReadiness {
		t.Helper()
		report, err := store.recoveryReadiness(ctx, clusterID)
		count := 0
		if want == "verified" {
			count = 1
		}
		if err != nil || len(report.VMs) != 1 || report.VMs[0].State != want || report.Verified != count ||
			report.VMs[0].Writer != current.Claim || report.ArchiveSHA256 != current.RecoveryArchive {
			t.Fatalf("readiness %s: %+v, %v", want, report, err)
		}
		return report.VMs[0]
	}
	checkState("awaiting-verification")
	request := RecoveryVMVerification{Writer: current.Claim, Disk: current.Disk, DefinitionRevision: strings.Repeat("3", 64)}
	wrongDisk := request
	wrongDisk.Disk.LocalDiskIdentity = strings.Repeat("4", 64)
	if _, err := store.verifyRecoveryVM(ctx, wrongDisk); !errors.Is(err, ErrRecoveryDiskUnconfirmed) {
		t.Fatalf("verification accepted a different disk: %v", err)
	}
	stale := request
	stale.Writer = current.LastTakeover.Previous
	if _, err := store.verifyRecoveryVM(ctx, stale); !errors.Is(err, ErrQuorumRecoveryVerification) {
		t.Fatalf("an earlier writer verified the disk: %v", err)
	}
	recorded, err := store.verifyRecoveryVM(ctx, request)
	if err != nil || recorded.WriterRevision <= 0 || recorded.Disk != current.Disk || recorded.DefinitionRevision != request.DefinitionRevision {
		t.Fatalf("verify recovered VM: %+v, %v", recorded, err)
	}
	if retry, err := store.verifyRecoveryVM(ctx, request); err != nil || retry != recorded {
		t.Fatalf("verification retry changed the receipt: %+v, %v", retry, err)
	}
	if row := checkState("verified"); row.Verification == nil || *row.Verification != recorded {
		t.Fatalf("report lost the exact verification receipt: %+v", row)
	}
	pause := RecoveryRestartRequest{Expected: current.Claim, Node: current.Claim.Owner,
		Operation: fixtureID(690), DefinitionSHA256: request.DefinitionRevision, Disk: current.Disk}
	if _, err := store.recoverRestart(ctx, RecoveryRestartPrepare, pause, true, nil); err != nil {
		t.Fatal(err)
	}
	checkState("restart-held")
	if _, err := store.verifyRecoveryVM(ctx, request); !errors.Is(err, ErrQuorumRecoveryVerification) {
		t.Fatalf("a held owner could verify the VM: %v", err)
	}
	if _, err := store.recoverRestart(ctx, RecoveryRestartCancel, pause, true, nil); err != nil {
		t.Fatal(err)
	}
	checkState("awaiting-verification")
	if renewed, err := store.verifyRecoveryVM(ctx, request); err != nil || renewed.WriterRevision <= recorded.WriterRevision {
		t.Fatalf("verification did not follow the updated writer revision: %+v, %v", renewed, err)
	}
	checkState("verified")
	if err := store.Authorize(ctx, current.Claim); !errors.Is(err, ErrOwnershipRecoveryHeld) {
		t.Fatalf("verification relaxed the normal ownership hold: %v", err)
	}
	t.Log("BBHYPER_QUORUM_RECOVERY_READINESS_VERIFIED_OK")
}

func testNativeRecoveryRange(t *testing.T, ctx context.Context, store *OwnershipStore) {
	t.Helper()
	const prefix = "/bbhyper/test/recovery-pagination/"
	const count = 131
	key := func(i int) string { return fmt.Sprintf("%s%03d", prefix, i) }
	for start := 0; start < count; start += 32 {
		var puts []clientv3.Op
		for i := start; i < min(start+32, count); i++ {
			puts = append(puts, clientv3.OpPut(key(i), "before"))
		}
		if _, err := store.recoveryTxn(ctx, nil, puts, nil); err != nil {
			t.Fatal(err)
		}
	}
	seen := 0
	revision, err := store.recoveryRange(ctx, prefix, 0, func(kv *mvccpb.KeyValue) error {
		if string(kv.Key) != key(seen) || string(kv.Value) != "before" {
			return fmt.Errorf("paged range saw %s = %s at index %d", kv.Key, kv.Value, seen)
		}
		seen++
		if seen == 1 {
			_, err := store.recoveryTxn(ctx, nil, []clientv3.Op{
				clientv3.OpPut(key(count-1), "after"), clientv3.OpPut(key(count), "after"),
			}, nil)
			return err
		}
		return nil
	})
	if err != nil || seen != count || revision <= 0 {
		t.Fatalf("recovery inventory did not use a fixed multi-page revision: %d rows at %d: %v", seen, revision, err)
	}
	t.Log("BBHYPER_QUORUM_RECOVERY_CATALOG_PAGED_OK")
}

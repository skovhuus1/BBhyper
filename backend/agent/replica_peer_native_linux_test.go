package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/host-os"
)

func TestReplicaLeaseFailure(t *testing.T) {
	missing := &os.PathError{Op: "open", Path: backup.NativeBackupStateDir, Err: os.ErrNotExist}
	if status, reason := replicaLeaseFailure(missing); status != http.StatusInternalServerError || reason.Code != "replica_transfer_unavailable" {
		t.Fatalf("missing transfer guard: %d %v", status, reason)
	}
	if status, reason := replicaLeaseFailure(backup.ErrBusy); status != http.StatusServiceUnavailable || reason.Code != "host_busy" {
		t.Fatalf("reboot reservation: %d %v", status, reason)
	}
	if reason := replicaRepositoryError(missing); reason.Code != "replica_transfer_missing" {
		t.Fatalf("missing repository: %v", reason)
	}
}

func TestNativeReplicaPeerTransfer(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_REPLICA_PEER") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable installed BBHyper host")
	}
	ctx := t.Context()
	require := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	require(os.MkdirAll(backup.NativeBackupStateDir, 0700))
	reservation := "/" + hostos.RebootReservation
	if _, err := os.Lstat(reservation); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the disposable host already has a reboot reservation: %v", err)
	}
	vm, replica, data := compute.NewID(), compute.NewID(), compute.NewID()
	sourceStore := mountReplicaPeerStore(t, "peer-source-"+vm[:8])
	targetStore := mountReplicaPeerStore(t, "peer-target-"+vm[:8])
	source, _, err := backup.OpenLocalDiskReplica(ctx, sourceStore, vm, replica, true)
	require(err)
	defer source.Close()
	disk := make([]byte, 3*backup.DiskChunkBytes)
	_, _ = rand.New(rand.NewSource(447)).Read(disk[:backup.DiskChunkBytes])
	publish := func(value byte, previous *backup.Point) backup.RecoveryPoint {
		t.Helper()
		id := compute.NewID()
		stage, err := source.BeginWithContext(ctx, id)
		require(err)
		defer stage.Close()
		disk[backup.DiskChunkBytes] = value
		var changes []backup.DiskRange
		mode, base := backup.FullDiskBackup, ""
		if previous != nil {
			changes = []backup.DiskRange{{Offset: backup.DiskChunkBytes, Length: 1}}
			mode, base = backup.IncrementalDiskBackup, previous.Manifest.ID
		}
		system, err := stage.WriteChunkedDisk(ctx, vm, uint64(len(disk)), bytes.NewReader(disk), previous, changes)
		require(err)
		extra, stored, err := stage.WriteChunkedDataDisk(ctx, vm, data, 1<<30, replicaPeerDataDisk(value), previous, changes)
		require(err)
		point, err := stage.Seal(backup.Manifest{
			Version: backup.MultiDiskVersion, ID: id, VMID: vm, CreatedAt: time.Now().UTC(), LiveReplica: true,
			Definition:   []byte(`{"dataDisks":[{"id":"` + data + `","slot":1,"sizeGiB":1}]}`),
			VirtualBytes: uint64(len(disk)), Files: []backup.File{system, extra},
			ChunkedDisk: &backup.ChunkedDisk{Mode: mode, BasePointID: base, StoredBytes: stage.ChunkedDiskStoredBytes()},
			ChunkedDataDisks: map[string]backup.ChunkedDataDisk{data: {VirtualBytes: 1 << 30,
				ChunkedDisk: backup.ChunkedDisk{Mode: mode, BasePointID: base, StoredBytes: stored}}},
		})
		require(err)
		require(stage.Publish())
		return point
	}
	first := publish(47, nil)
	base, err := source.OpenPoint(first.Manifest.ID)
	require(err)
	defer base.Close()
	second := publish(0, base)

	_, _, controller := startTestAgent(t, http.NotFoundHandler())
	authority := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: controller.Certificate[0]})
	baseTLS, err := ServerTLS(authority)
	require(err)
	sourcePeer, err := NewISOPeer(baseTLS.ClientCAs)
	require(err)
	targetPeer, err := NewISOPeer(baseTLS.ClientCAs)
	require(err)
	foreignPeer, err := NewISOPeer(baseTLS.ClientCAs)
	require(err)
	sourceID, targetID := compute.NewID(), compute.NewID()
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{22}, 32))
	var interrupt, heldRebootLease atomic.Bool
	start := func(peer *ISOPeer, id string) *Client {
		t.Helper()
		handler, err := Handler(token, id, func(context.Context) (Snapshot, error) {
			return Snapshot{Protocol: ProtocolVersion, AgentID: id, Hostname: "replica-fixture", Version: "ci", Kernel: "6.12",
				Resources: []Resource{{Kind: "host", ExternalID: id, Name: "Peer", Node: "replica-fixture", Status: "online"}}}, nil
		}, nil, nil, nil, nil, nil, nil, nil, NativeOperations{ISOPeer: peer})
		require(err)
		secured := peer.Handler(handler)
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if id == sourceID && strings.HasPrefix(r.URL.Path, replicaPeerPath) && interrupt.CompareAndSwap(true, false) {
				secured.ServeHTTP(&brokenISOResponse{ResponseWriter: w, remaining: 1152}, r)
				return
			}
			if id == sourceID && strings.HasPrefix(r.URL.Path, replicaPeerPath) {
				heldRebootLease.Store(errors.Is(backup.CheckNativeBackupTransfers(), backup.ErrBusy))
			}
			secured.ServeHTTP(w, r)
		}))
		server.TLS = peer.TLS(baseTLS)
		server.StartTLS()
		t.Cleanup(server.Close)
		trust := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
		client, err := NewClient(server.URL, token, trust, controller)
		require(err)
		t.Cleanup(client.Close)
		return client
	}
	provider, destination := start(sourcePeer, sourceID), start(targetPeer, targetID)
	if _, err := provider.Inventory(ctx); err != nil {
		t.Fatalf("management mTLS: %v", err)
	}
	full := ReplicaPeerCopy{ReplicaID: replica, SourceStoreID: sourceStore, DestinationStoreID: targetStore,
		Spec: backup.ReplicaTransferSpec{VMID: vm, PointID: first.Manifest.ID, ManifestSHA256: first.SHA256}}
	delta := full
	delta.Spec.PointID, delta.Spec.ManifestSHA256 = second.Manifest.ID, second.SHA256
	delta.Spec.BasePointID, delta.Spec.BaseManifestSHA256 = first.Manifest.ID, first.SHA256
	job := compute.NewID()
	path := replicaControlPath + job + "/"
	offer := ReplicaOfferRequest{ReplicaID: replica, StoreID: sourceStore, Spec: full.Spec, DestinationPin: targetPeer.pin}
	var grant replicaPeerToken
	require(provider.jsonOperation(ctx, sourceID, path+"offer", offer, &grant))
	expectStatus := func(client *http.Client, path string, expected int) {
		t.Helper()
		response, err := client.Get(provider.endpoint + path)
		require(err)
		defer response.Body.Close()
		if response.StatusCode != expected {
			t.Fatalf("%s: got HTTP %d instead of %d", path, response.StatusCode, expected)
		}
	}
	withOtherToken, err := targetPeer.peerHTTPClient(provider.certificate, token)
	require(err)
	defer withOtherToken.CloseIdleConnections()
	expectStatus(withOtherToken, "/v1/inventory", http.StatusForbidden)
	expectStatus(withOtherToken, replicaPeerPath+job, http.StatusNotFound)
	foreign, err := foreignPeer.peerHTTPClient(provider.certificate, grant.Token)
	require(err)
	defer foreign.CloseIdleConnections()
	if response, err := foreign.Get(provider.endpoint + replicaPeerPath + job); err == nil {
		response.Body.Close()
		t.Fatal("foreign agent was accepted with the correct transfer token")
	}
	withGrant, err := targetPeer.peerHTTPClient(provider.certificate, grant.Token)
	require(err)
	defer withGrant.CloseIdleConnections()
	expectStatus(withGrant, replicaPeerPath+compute.NewID(), http.StatusNotFound)
	expectStatus(withGrant, replicaPeerPath+job+"?other=1", http.StatusNotFound)
	sourcePeer.mu.Lock()
	sourcePeer.replica.grants[job].until = time.Now().Add(-time.Second)
	sourcePeer.mu.Unlock()
	if response, err := withGrant.Get(provider.endpoint + replicaPeerPath + job); err == nil {
		response.Body.Close()
		if response.StatusCode != http.StatusNotFound {
			t.Fatalf("expired grant returned HTTP %d", response.StatusCode)
		}
	}
	require(provider.jsonOperation(ctx, sourceID, path+"offer", offer, &grant))
	require(provider.jsonOperation(ctx, sourceID, path+"revoke", grant, &struct{}{}))
	revoked, err := targetPeer.peerHTTPClient(provider.certificate, grant.Token)
	require(err)
	defer revoked.CloseIdleConnections()
	if response, err := revoked.Get(provider.endpoint + replicaPeerPath + job); err == nil {
		response.Body.Close()
		t.Fatal("revoked grant still accepted the peer client")
	}
	require(os.WriteFile(reservation, []byte(job+"\n"), 0600))
	_, blocked := provider.CopyReplicaPoint(ctx, sourceID, destination, targetID, job, full)
	require(os.Remove(reservation))
	var rejection VMError
	if !errors.As(blocked, &rejection) || rejection.Code != "host_busy" {
		t.Fatalf("write while reboot is reserved: %v", blocked)
	}
	if _, err := provider.CopyReplicaPoint(ctx, sourceID, destination, targetID, job, delta); !errors.As(err, &rejection) || rejection.Code != ReplicaTransferBaseError {
		t.Fatalf("delta without a destination base: %v", err)
	}
	fullReceipt, err := provider.CopyReplicaPoint(ctx, sourceID, destination, targetID, job, full)
	require(err)
	if !heldRebootLease.Load() || !fullReceipt.Live || fullReceipt.Reused {
		t.Fatalf("full receipt or reboot lease: %+v held=%v", fullReceipt, heldRebootLease.Load())
	}
	interrupt.Store(true)
	job = compute.NewID()
	if _, err := provider.CopyReplicaPoint(ctx, sourceID, destination, targetID, job, delta); !errors.As(err, &rejection) ||
		rejection.Code != "replica_transfer_interrupted" {
		t.Fatalf("interrupted transfer: %v", err)
	}
	received, _, err := backup.OpenLocalDiskReplica(ctx, targetStore, vm, replica, false)
	require(err)
	defer received.Close()
	points, err := received.List()
	require(err)
	if len(points) != 1 || points[0].SHA256 != first.SHA256 {
		t.Fatalf("incomplete point published: %+v", points)
	}
	next, err := provider.CopyReplicaPoint(ctx, sourceID, destination, targetID, job, delta)
	require(err)
	reused, err := provider.CopyReplicaPoint(ctx, sourceID, destination, targetID, job, delta)
	require(err)
	if next.Reused || !reused.Reused || next.ManifestSHA256 != reused.ManifestSHA256 ||
		!next.CapturedAt.Equal(reused.CapturedAt) || next.BytesReceived >= fullReceipt.BytesReceived {
		t.Fatalf("full=%+v delta=%+v retry=%+v", fullReceipt, next, reused)
	}
	t.Logf("verified receipts: full %d bytes, delta %d bytes, reused %t", fullReceipt.BytesReceived, next.BytesReceived, reused.Reused)
	for id, want := range map[string]byte{first.Manifest.ID: 47, second.Manifest.ID: 0} {
		point, err := received.OpenPoint(id)
		require(err)
		defer point.Close()
		require(point.Verify(ctx))
		for _, diskID := range []string{"", data} {
			entry, _, err := point.Manifest.DiskFile(diskID)
			require(err)
			file, err := point.MaterializeDiskIndex(ctx, entry.Name, t.TempDir())
			require(err)
			var content [1]byte
			_, err = file.ReadAt(content[:], backup.DiskChunkBytes)
			file.Close()
			if err != nil || content[0] != want {
				t.Fatalf("restored disk %q at %s: got %d instead of %d, err=%v", diskID, id, content[0], want, err)
			}
		}
	}
	require(backup.CheckNativeBackupTransfers())
}

type replicaPeerDataDisk byte

func (d replicaPeerDataDisk) ReadAt(buf []byte, offset int64) (int, error) {
	clear(buf)
	if offset == backup.DiskChunkBytes {
		buf[0] = byte(d)
	}
	return len(buf), nil
}

func mountReplicaPeerStore(t *testing.T, name string) string {
	t.Helper()
	run := func(command string, args ...string) {
		t.Helper()
		if output, err := exec.Command(command, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v: %s", command, args, err, output)
		}
	}
	file := filepath.Join(t.TempDir(), "peer-store.img")
	mount := filepath.Join("/mnt/bbhyper-backup-volumes", name)
	run("truncate", "-s", "2G", file)
	run("mkfs.ext4", "-F", "-q", file)
	if err := os.MkdirAll(mount, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(mount) })
	run("mount", "-o", "loop", file, mount)
	t.Cleanup(func() { run("umount", mount) })
	stores, err := backup.VMDataStoreChoices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, store := range stores {
		if store.Name == name {
			return store.ID
		}
	}
	t.Fatal("the test datastore was not found")
	return ""
}

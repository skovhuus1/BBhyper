package agent

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
	"virtualization-platform/update-engine"
)

func TestLinuxAlarmObservations(t *testing.T) {
	value := memoryStallAverage("some avg10=20.00 avg60=10.62 avg300=0.11 total=123\nfull avg10=1.00 avg60=0.33 avg300=0.32 total=5\n")
	if value == nil || *value != 10.62 {
		t.Fatalf("unexpected 60-second memory stall value: %v", value)
	}
	for _, invalid := range []string{"", "full avg60=1.0", "some avg60=NaN", "some avg60=101", "some avg60=-1"} {
		if memoryStallAverage(invalid) != nil {
			t.Fatalf("invalid PSI sample treated as measurement: %q", invalid)
		}
	}
	const vm = "61f7848f-87fd-408a-a77d-f94f289e5b70"
	states := parseFailedVMServices("bbhyper-vm@" + vm + ".service loaded failed failed guest\n" +
		"bbhyper-vm@d6bd1f26-c2bf-48f1-a72e-e4df3e0298c4.service loaded inactive dead guest\n" +
		"bbhyper-vm@invalid.service loaded failed failed wrong unit\n")
	if len(states) != 1 || !states[vm] || domainState("guest-panicked") != "crashed" || domainState("shutdown") != "stopping" {
		t.Fatalf("unexpected VM failure classification: %v", states)
	}
}

func TestInventoryRequiresVerifiedHostAndToken(t *testing.T) {
	const id = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	const poolGUID = "18446744073709551615"
	after := cluster.HAEventCursor{ClusterID: compute.NewID(), QuorumID: "1234567890abcdef", Revision: 17}
	event := cluster.HAFailoverEvent{Handoff: cluster.Handoff{ID: compute.NewID(), HAApproval: compute.NewID(),
		Previous: cluster.Claim{VM: cluster.VM{ClusterID: after.ClusterID, ID: compute.NewID()}, Generation: 1,
			Owner: cluster.NodeBoot{NodeID: compute.NewID(), BootID: compute.NewID()}},
		Destination: cluster.NodeBoot{NodeID: id, BootID: compute.NewID()}},
		ConfirmedAt: time.Now().UTC().Truncate(time.Second)}
	poolSize := uint64(64 << 30)
	boot := compute.NewID()
	inventory := Snapshot{
		Protocol: ProtocolVersion, AgentID: id, Hostname: "bbhyper-test", Version: "0.1.0", Kernel: "6.12",
		Resources: []Resource{{Kind: "host", ExternalID: id, Name: "bbhyper-test", Node: "bbhyper-test", Status: "online"}},
		Capabilities: Capabilities{HostRestartBootID: boot, ZFS: &storage.ZFSInventory{State: "available", Pools: []storage.ZFSPool{
			{Name: "CI pool", GUID: poolGUID, Health: "DEGRADED", SizeBytes: &poolSize},
		}}},
		UpdateInstall: &update.NodeInstallReceipt{PlanID: strings.Repeat("a", 64), ManifestID: strings.Repeat("b", 64),
			Channel: "stable", PreviousVersion: "0.0.1", Version: "0.1.0"},
		GuestRestart: &update.GuestRestartWitness{OperationID: compute.NewID(), NodeID: id,
			OldBootID: compute.NewID(), NewBootID: boot, Kind: "restart"},
	}
	for _, invalid := range []update.GuestRestartWitness{
		{OperationID: compute.NewID(), NodeID: compute.NewID(), OldBootID: compute.NewID(), NewBootID: boot, Kind: "restart"},
		{OperationID: compute.NewID(), NodeID: id, OldBootID: boot, NewBootID: boot, Kind: "restart"},
		{OperationID: compute.NewID(), NodeID: id, OldBootID: compute.NewID(), NewBootID: compute.NewID(), Kind: "restart"},
	} {
		wrong := inventory
		wrong.GuestRestart = &invalid
		if !errors.Is(wrong.Validate(), ErrProtocol) {
			t.Fatalf("the inventory accepted evidence for a different agent or boot: %+v", invalid)
		}
	}
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{26}, 32))
	handler, err := Handler(token, id, func(context.Context) (Snapshot, error) { return inventory, nil },
		func(_ context.Context, id string, request VMRequest) (VMResult, error) {
			if request.UbuntuProfile != nil {
				return VMResult{ID: id, State: "starting"}, nil
			}
			return VMResult{ID: id, State: "stopped"}, nil
		}, nil, func(_ context.Context, id string, input FinishInstallationInput) (VMResult, error) {
			if input.Name != "verified.iso" {
				return VMResult{}, VMError{"vm_iso_changed"}
			}
			return VMResult{ID: id, State: "running"}, nil
		}, func(_ context.Context, id string, _ UbuntuVerification) (UbuntuResult, error) {
			return UbuntuResult{Phase: compute.UbuntuBooting, VMResult: VMResult{ID: id, State: "starting"}}, nil
		}, nil, nil, nil, NativeOperations{HAFailovers: func(_ context.Context, node string, cursor cluster.HAEventCursor) (*cluster.HAEventPage, error) {
			if cursor != after || node != id {
				return nil, errors.New("fixture event cursor not available")
			}
			cursor.Revision++
			return &cluster.HAEventPage{Next: cursor, Entries: []cluster.HAEventEntry{{Revision: cursor.Revision, Event: event}}}, nil
		}, ReadZFSDatasets: func(_ context.Context, _ string, query ZFSPoolQuery) (storage.ZFSDatasetInventory, error) {
			return storage.ZFSDatasetInventory{Pool: "CI pool", PoolGUID: query.PoolGUID, Datasets: []storage.ZFSDataset{
				{Name: "CI pool/docs", GUID: "2", Type: "filesystem", Compression: "lz4"},
			}, CompressionOptions: []string{"on", "off", "lz4"}}, nil
		}, ChangeZFSDataset: func(_ context.Context, _ string, input storage.ZFSChange) (storage.ZFSChangeResult, error) {
			return storage.ZFSChangeResult{DatasetGUID: input.DatasetGUID, Compression: input.Compression}, nil
		}, ReadZFSScrub: func(_ context.Context, _ string, input ZFSPoolQuery) (storage.ZFSScrubStatus, error) {
			return storage.ZFSScrubStatus{PoolGUID: input.PoolGUID, Pool: "CI pool", State: "idle", CanStart: true}, nil
		}, ScrubZFS: func(_ context.Context, _ string, input ZFSPoolQuery) (ZFSScrubRun, error) {
			return ZFSScrubRun{PoolGUID: input.PoolGUID}, nil
		}, ReadZFSPoolCandidates: func(context.Context, string, struct{}) (storage.ZFSPoolCandidates, error) {
			return storage.ZFSPoolCandidates{Disks: []storage.ZFSPoolDisk{}}, nil
		}, CreateZFSPool: func(_ context.Context, _ string, plan storage.ZFSPoolCreatePlan) (storage.ZFSPoolCreated, error) {
			return storage.ZFSPoolCreated{Pool: plan.Name, PoolGUID: poolGUID, Layout: plan.Layout, MemberCount: len(plan.Disks)}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	server, trust, auth := startTestAgent(t, handler)
	withoutIdentity, err := NewClient(server.URL, token, trust, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer withoutIdentity.Close()
	if _, err := withoutIdentity.Inventory(t.Context()); err == nil {
		t.Fatal("expected mTLS rejection with a token alone")
	}
	client, err := NewClient(server.URL, token, trust, auth)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	observed, err := client.Inventory(t.Context())
	if err != nil || observed.AgentID != id || !reflect.DeepEqual(observed.Resources, inventory.Resources) {
		t.Fatalf("unexpected inventory %v, %v", observed, err)
	}
	if observed.GuestRestart == nil || *observed.GuestRestart != *inventory.GuestRestart {
		t.Fatalf("the verified agent response dropped the guest restart evidence: %+v", observed.GuestRestart)
	}
	if observed.HAFailovers != nil {
		t.Fatal("an unavailable HA journal should not interrupt inventory or advance its cursor")
	}
	withEvents, err := client.InventorySince(t.Context(), after)
	if err != nil || withEvents.HAFailovers == nil || withEvents.HAFailovers.Next.Revision != after.Revision+1 ||
		len(withEvents.HAFailovers.Entries) != 1 || withEvents.HAFailovers.Entries[0].Event != event {
		t.Fatalf("the HA cursor and event did not survive mTLS transport: %+v, %v", withEvents.HAFailovers, err)
	}
	if observed.UpdateInstall == nil || *observed.UpdateInstall != *inventory.UpdateInstall {
		t.Fatalf("the installation receipt did not survive mTLS transport: %+v", observed.UpdateInstall)
	}
	zfs := observed.Capabilities.ZFS
	if zfs == nil || zfs.State != "available" || len(zfs.Pools) != 1 || zfs.Pools[0].GUID != poolGUID ||
		zfs.Pools[0].Name != "CI pool" || zfs.Pools[0].Health != "DEGRADED" ||
		zfs.Pools[0].SizeBytes == nil || *zfs.Pools[0].SizeBytes != poolSize || zfs.Pools[0].FreeBytes != nil {
		t.Fatalf("ZFS pool inventory did not survive mTLS transport: %+v", zfs)
	}
	datasets, err := client.ReadZFSDatasets(t.Context(), id, poolGUID)
	if err != nil || len(datasets.Datasets) != 1 || datasets.Datasets[0].Name != "CI pool/docs" ||
		datasets.Datasets[0].Compression != "lz4" {
		t.Fatalf("unexpected ZFS datasets over mTLS: %+v, %v", datasets, err)
	}
	if _, err := withoutIdentity.ReadZFSDatasets(t.Context(), id, poolGUID); err == nil {
		t.Fatal("expected mTLS rejection of dataset inventory with a token alone")
	}
	change := storage.ZFSChange{PoolGUID: poolGUID, DatasetGUID: "2", Dataset: "CI pool/docs",
		Action: "compression", PreviousCompression: "off", Compression: "lz4"}
	zfsChange, err := client.ChangeZFSDataset(t.Context(), id, "648c1b65-56d1-4167-8ba3-ac8ef58e77ff", change)
	if err != nil || !zfsChange.Matches(change) {
		t.Fatalf("unexpected ZFS change result over mTLS: %+v, %v", zfsChange, err)
	}
	if _, err := withoutIdentity.ChangeZFSDataset(t.Context(), id, "648c1b65-56d1-4167-8ba3-ac8ef58e77ff", change); err == nil {
		t.Fatal("expected mTLS rejection of ZFS changes with a token alone")
	}
	scrubStatus, err := client.ReadZFSScrub(t.Context(), id, poolGUID)
	if err != nil || scrubStatus.State != "idle" || !scrubStatus.CanStart {
		t.Fatalf("unexpected scrub status over mTLS: %+v, %v", scrubStatus, err)
	}
	scrubRun, err := client.ScrubZFS(t.Context(), id, "92ec0f45-f16e-4be6-ae63-199b2d010185", poolGUID)
	if err != nil || scrubRun.PoolGUID != poolGUID || scrubRun.Status != nil {
		t.Fatalf("unexpected scrub request result over mTLS: %+v, %v", scrubRun, err)
	}
	if _, err := withoutIdentity.ScrubZFS(t.Context(), id, "92ec0f45-f16e-4be6-ae63-199b2d010185", poolGUID); err == nil {
		t.Fatal("expected mTLS rejection of ZFS scrub with a token alone")
	}
	candidates, err := client.ReadZFSPoolCandidates(t.Context(), id)
	if err != nil || candidates.Disks == nil {
		t.Fatalf("unexpected pool candidates over mTLS: %+v, %v", candidates, err)
	}
	poolPlan := storage.ZFSPoolCreatePlan{Name: "ci-pool", Layout: "single", Disks: []storage.ZFSPoolDiskRef{
		{ID: strings.Repeat("a", 64), Revision: strings.Repeat("b", 64)},
	}}
	poolResult, err := client.CreateZFSPool(t.Context(), id, "98ec0f45-f16e-4be6-ae63-199b2d010185", poolPlan)
	if err != nil || !poolResult.Matches(poolPlan) || poolResult.PoolGUID != poolGUID {
		t.Fatalf("unexpected pool result over mTLS: %+v, %v", poolResult, err)
	}
	if _, err := withoutIdentity.CreateZFSPool(t.Context(), id, "98ec0f45-f16e-4be6-ae63-199b2d010185", poolPlan); err == nil {
		t.Fatal("expected mTLS rejection of pool creation with a token alone")
	}
	zfs.Pools[0].GUID = "not-a-guid"
	if err := observed.Validate(); !errors.Is(err, ErrProtocol) {
		t.Fatalf("invalid pool identity from a host was accepted: %v", err)
	}
	observed.Capabilities.ZFS = nil
	if err := observed.Validate(); err != nil {
		t.Fatalf("an older host without ZFS inventory was rejected: %v", err)
	}
	observed.Version = "0.0.1"
	if err := observed.Validate(); !errors.Is(err, ErrProtocol) {
		t.Fatalf("a future receipt was accepted for the running version: %v", err)
	}
	const vmID = "7befbab0-27eb-4101-837f-6c2b97a8a103"
	input := VMRequest{Name: "CI", VCPUs: 1, MemoryMiB: 128, DiskGiB: 1}
	result, err := client.CreateVM(t.Context(), id, vmID, input)
	if err != nil || result.ID != vmID || result.State != "stopped" {
		t.Fatalf("unexpected create result %v, %v", result, err)
	}
	var failure VMError
	if _, err := client.CreateVM(t.Context(), vmID, vmID, input); !errors.As(err, &failure) || failure.Code != "host_identity" {
		t.Fatalf("expected a wrong-agent rejection, got %v", err)
	}
	if _, err := withoutIdentity.CreateVM(t.Context(), id, vmID, input); err == nil {
		t.Fatal("expected mTLS rejection of VM creation with a token alone")
	}
	media := FinishInstallationInput{ISOAttachment: compute.ISOAttachment{Name: "verified.iso"}}
	result, err = client.FinishInstallation(t.Context(), id, vmID, media)
	if err != nil || result.ID != vmID || result.State != "running" {
		t.Fatalf("unexpected eject result %v, %v", result, err)
	}
	if _, err := client.FinishInstallation(t.Context(), vmID, vmID, media); !errors.As(err, &failure) || failure.Code != "host_identity" {
		t.Fatalf("expected a wrong-agent rejection, got %v", err)
	}
	if _, err := withoutIdentity.FinishInstallation(t.Context(), id, vmID, media); err == nil {
		t.Fatal("expected mTLS rejection of ISO eject with a token alone")
	}
	ubuntu := VMRequest{Name: "CI Ubuntu", VCPUs: 2, MemoryMiB: 4096, DiskGiB: 16,
		ISO: "ubuntu-24.04-live-server-amd64.iso", Start: true,
		ISOSHA256:     "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		UbuntuProfile: &compute.UbuntuProfile{Hostname: "ci-ubuntu", Username: "ubuntuqa"}}
	result, err = client.CreateVM(t.Context(), id, vmID, ubuntu)
	if err != nil || result.ID != vmID || result.State != "starting" {
		t.Fatalf("unexpected Ubuntu start result %v, %v", result, err)
	}
	verification, err := client.VerifyUbuntu(t.Context(), id, vmID)
	if err != nil || verification.Phase != compute.UbuntuBooting || verification.ID != vmID {
		t.Fatalf("invalid Ubuntu stage from agent: %v, %v", verification, err)
	}
	if _, err := client.VerifyUbuntu(t.Context(), vmID, vmID); !errors.As(err, &failure) || failure.Code != "host_identity" {
		t.Fatalf("expected a wrong-agent rejection, got %v", err)
	}
	if _, err := withoutIdentity.VerifyUbuntu(t.Context(), id, vmID); err == nil {
		t.Fatal("expected mTLS rejection of Ubuntu verification with a token alone")
	}

	wrongToken := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{57}, 32))
	client, err = NewClient(server.URL, wrongToken, trust, auth)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_, err = client.Inventory(t.Context())
	var rejection *HTTPError
	if !errors.As(err, &rejection) || rejection.Status != http.StatusUnauthorized {
		t.Fatalf("unexpected authentication result: %v", err)
	}
	if _, err := NewClient(server.URL, token, "", auth); !errors.Is(err, ErrConfiguration) {
		t.Fatalf("expected rejection with missing trust, got %v", err)
	}
}

func startTestAgent(t *testing.T, handler http.Handler) (*httptest.Server, string, *tls.Certificate) {
	t.Helper()
	return startTestAgentTLS(t, handler, false)
}

func startTestAgentTLS(t *testing.T, handler http.Handler, peerTLS bool) (*httptest.Server, string, *tls.Certificate) {
	t.Helper()
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Minute),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	raw, err := x509.CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	client := &tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: privateKey}
	server := httptest.NewUnstartedServer(handler)
	server.TLS, err = ServerTLS(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}))
	if err != nil {
		t.Fatal(err)
	}
	if peerTLS {
		peer, err := NewISOPeer(server.TLS.ClientCAs)
		if err != nil {
			t.Fatal(err)
		}
		server.TLS = peer.TLS(server.TLS)
		server.Config.Handler = peer.Handler(handler)
	}
	server.StartTLS()
	t.Cleanup(server.Close)
	trust := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	return server, trust, client
}

func TestLXCInventoryStates(t *testing.T) {
	rows, err := lxcInventory("NAME         STATE\napp          RUNNING\ndb server    FROZEN\ntest    STOPPED\n", "host")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Status != "running" || rows[1].Name != "db server" ||
		rows[1].Status != "suspended" || rows[2].Status != "stopped" {
		t.Fatalf("unexpected inventory %v", rows)
	}
}

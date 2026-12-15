package inventory

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/migrations"
	"virtualization-platform/storage-engine"
)

func TestLiveIOWait(t *testing.T) {
	now := time.Now()
	before := now.Add(-time.Minute)
	sample := func(clock, total, wait int64) *agent.MetricCounters {
		return &agent.MetricCounters{Generation: strings.Repeat("a", 64), ClockMicros: clock,
			CPU: &agent.ProcessorCounters{Total: total, IOWait: &wait}}
	}
	previous := sample(1, 100, 10)
	latest := sample(60_000_001, 300, 35)
	check := func(want float64) {
		t.Helper()
		got := liveMetricValues(now, latest, &before, previous).IOWaitPercent
		if want < 0 && got != nil || want >= 0 && (got == nil || *got != want) {
			t.Fatalf("unexpected I/O wait %v, want %v (negative means absent)", got, want)
		}
	}
	check(12.5)
	for _, wait := range []int64{10, 9, 211} {
		*latest.CPU.IOWait = wait
		if wait == 10 {
			check(0)
		} else {
			check(-1)
		}
	}
	latest.CPU.IOWait = nil
	check(-1)
	latest = sample(60_000_001, 300, 35)
	latest.Generation = strings.Repeat("b", 64)
	check(-1)
	latest.Generation = previous.Generation
	before = now.Add(-2 * time.Minute)
	check(-1)
}

func TestMetricHistoryDatabase(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_METRICS_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, dsn)
	must(err)
	defer db.Close()
	must(migrations.Apply(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil))))
	var owner, foreign, site, host, resource string
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('metrics lab') RETURNING id::text").Scan(&owner))
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('another organization') RETURNING id::text").Scan(&foreign))
	must(db.QueryRow(ctx, "INSERT INTO datacenters (organization_id,name) VALUES ($1,'lab') RETURNING id::text", owner).Scan(&site))
	const agentID = "9c2cba21-d379-41aa-8de0-bc6972e1cfbb"
	must(db.QueryRow(ctx, `INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
		hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		VALUES ($1,$2,$3,'lab','https://fixture.invalid','lab','test','6.12','{}','reachable',now(),now()) RETURNING id::text`,
		owner, site, agentID).Scan(&host))
	var now time.Time
	must(db.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now))
	epoch := strings.Repeat("a", 64)
	diskSource := strings.Repeat("b", 64)
	netSource := strings.Repeat("c", 64)
	diskID := strings.Repeat("d", 64)
	ram := int64(4 * 1024 * 1024)
	store := func(at time.Time, sample agent.MetricCounters) {
		t.Helper()
		snapshot := agent.Snapshot{Resources: []agent.Resource{
			{Kind: "host", ExternalID: agentID, Name: "lab", Node: "lab", Status: "online", Metrics: &sample},
		}}
		must(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return saveResources(ctx, tx, host, at, snapshot) }))
	}
	base := now.Truncate(time.Minute).Add(-10 * time.Minute)
	zeroWait, measuredWait, decreasedWait := int64(0), int64(50), int64(49)
	idle, busy := int64(0), int64(9000)
	first := agent.MetricCounters{Generation: epoch, ClockMicros: 30000000, MemoryBytes: &ram,
		CPU:     &agent.ProcessorCounters{Busy: 100, Total: 500, IOWait: &zeroWait},
		Disk:    &agent.ByteCounters{Source: diskSource, Input: 0, Output: 0},
		Network: &agent.ByteCounters{Source: netSource, Input: 0, Output: 0},
		PhysicalDisks: map[string]agent.PhysicalDiskCounters{
			diskID: {Source: diskSource, BusyMillis: &idle},
		},
	}
	store(now.Add(-72*time.Hour), first)
	legacy := first
	legacy.ClockMicros = 1000000
	legacy.CPU = &agent.ProcessorCounters{Busy: 10, Total: 100}
	legacy.PhysicalDisks = nil
	store(base.Add(-2*time.Minute), legacy)
	store(base.Add(-30*time.Second), first)
	second := agent.MetricCounters{Generation: epoch, ClockMicros: 60000000, MemoryBytes: &ram,
		CPU:     &agent.ProcessorCounters{Busy: 200, Total: 900, IOWait: &measuredWait},
		Disk:    &agent.ByteCounters{Source: diskSource, Input: 6000, Output: 9000},
		Network: &agent.ByteCounters{Source: netSource, Input: 12000, Output: 15000},
		PhysicalDisks: map[string]agent.PhysicalDiskCounters{
			diskID: {Source: diskSource, BusyMillis: &busy, ReadOperations: 60, WriteOperations: 90,
				ReadBytes: 61440, WriteBytes: 92160, ReadMillis: 420, WriteMillis: 540},
		},
	}
	store(base, second)
	store(base.Add(time.Second), second)
	third := second
	third.ClockMicros += time.Minute.Microseconds()
	third.CPU = &agent.ProcessorCounters{Busy: 300, Total: 1200, IOWait: &measuredWait}
	third.PhysicalDisks = map[string]agent.PhysicalDiskCounters{
		diskID: {Source: strings.Repeat("e", 64), BusyMillis: &idle},
	}
	store(base.Add(time.Minute), third)
	fourth := third
	fourth.ClockMicros += time.Minute.Microseconds()
	fourth.CPU = &agent.ProcessorCounters{Busy: 400, Total: 1500, IOWait: &decreasedWait}
	fourth.PhysicalDisks = nil
	store(base.Add(2*time.Minute), fourth)
	store(base.Add(3*time.Minute), agent.MetricCounters{
		Generation: strings.Repeat("f", 64), ClockMicros: 1000, MemoryBytes: &ram, CPU: second.CPU, Disk: second.Disk, Network: second.Network,
	})
	must(db.QueryRow(ctx, "SELECT id::text FROM host_resources WHERE host_id=$1", host).Scan(&resource))
	service := New(db, nil, nil, 48*time.Hour)
	history, err := service.MetricHistory(ctx, owner, resource, "1h")
	must(err)
	if !history.Stale || len(history.Points) != 6 || history.LastSampleAt == nil || !history.LastSampleAt.Equal(base.Add(3*time.Minute)) {
		t.Fatalf("unexpected range or freshness: %+v", history)
	}
	measured := history.Points[2]
	assertMetric := func(name string, value *float64, want float64) {
		t.Helper()
		if value == nil || *value != want {
			t.Fatalf("%s: got %v, want %v", name, value, want)
		}
	}
	assertMetric("CPU", measured.CPUPercent, 25)
	assertMetric("I/O wait", measured.IOWaitPercent, 12.5)
	assertMetric("zero I/O wait", history.Points[3].IOWaitPercent, 0)
	if history.Points[0].IOWaitPercent != nil || history.Points[1].IOWaitPercent != nil || history.Points[4].IOWaitPercent != nil {
		t.Fatal("I/O wait was inferred from a missing or decreasing counter")
	}
	assertMetric("RAM", measured.MemoryBytes, float64(ram))
	assertMetric("reads", measured.DiskReadBytesPS, 200)
	assertMetric("writes", measured.DiskWriteBytesPS, 300)
	assertMetric("receive", measured.ReceiveBytesPS, 400)
	assertMetric("send", measured.SendBytesPS, 500)
	reboot := history.Points[5]
	if reboot.CPUPercent != nil || reboot.IOWaitPercent != nil || reboot.DiskReadBytesPS != nil || reboot.ReceiveBytesPS != nil {
		t.Fatalf("counter reset became a rate: %+v", reboot)
	}
	if _, err := service.MetricHistory(ctx, foreign, resource, "1h"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign history lookup returned %v", err)
	}
	_, err = db.Exec(ctx, `UPDATE host_connections SET physical_disks=$2,physical_disks_current=true WHERE id=$1`,
		host, []agent.Disk{{ID: diskID, Device: "/dev/vdb"}})
	must(err)
	diskHistory, err := service.PhysicalDiskHistory(ctx, owner, host, diskID, "1h")
	must(err)
	if !diskHistory.Stale || len(diskHistory.Points) != 1 {
		t.Fatalf("disk replacement or missing sample became a rate: %+v", diskHistory)
	}
	diskPoint := diskHistory.Points[0]
	assertMetric("read IOPS", diskPoint.DiskReadIOPS, 2)
	assertMetric("write IOPS", diskPoint.DiskWriteIOPS, 3)
	assertMetric("read throughput", diskPoint.DiskReadBytesPS, 2048)
	assertMetric("write throughput", diskPoint.DiskWriteBytesPS, 3072)
	assertMetric("read latency", diskPoint.DiskReadLatency, 7)
	assertMetric("write latency", diskPoint.DiskWriteLatency, 6)
	assertMetric("busy time", diskPoint.DiskBusyPercent, 30)
	if _, err := service.PhysicalDiskHistory(ctx, foreign, host, diskID, "1h"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign disk history lookup returned %v", err)
	}
	visible, err := service.List(ctx, owner)
	must(err)
	if len(visible.Resources) != 1 || visible.Resources[0].Metrics != nil {
		t.Fatal("raw counters leaked into the inventory response")
	}
	must(service.pruneMetricHistory(ctx))
	var old, recent int
	must(db.QueryRow(ctx, `SELECT count(*) FILTER(WHERE observed_at<now()-interval '2 days'),
		count(*) FILTER(WHERE observed_at>=now()-interval '2 days')
		FROM resource_metric_samples WHERE resource_id=$1`, resource).Scan(&old, &recent))
	if old != 0 || recent != 6 {
		t.Fatalf("retention or sample coalescing failed: old=%d recent=%d", old, recent)
	}

	t.Run("future counters cannot make stale resources look live", func(t *testing.T) {
		future := now.Add(time.Hour)
		_, err := db.Exec(ctx, `INSERT INTO resource_metric_samples(resource_id,bucket,observed_at,counters)
			VALUES ($1,$2,$2,$3)`, resource, future, second)
		if err != nil {
			t.Fatal(err)
		}
		res, err := service.MetricHistory(ctx, owner, resource, "1h")
		if err != nil || !res.Stale || res.LastSampleAt == nil || !res.LastSampleAt.Equal(base.Add(3*time.Minute)) {
			t.Fatalf("future host sample affected freshness: %+v %v", res, err)
		}
		disk, err := service.PhysicalDiskHistory(ctx, owner, host, diskID, "1h")
		if err != nil || !disk.Stale || disk.LastSampleAt != nil {
			t.Fatalf("future disk sample affected freshness: %+v %v", disk, err)
		}
	})

	const filesystemID = "9c2cba21-d379-41aa-8de0-bc6972e1cfbb"
	const vmStoreID = "ed7ae033-a6c5-4e88-9f22-6b3dee789f58"
	capabilities := agent.Capabilities{Storage: agent.Runtime{Available: true}}
	datastore := agent.Resource{Kind: "storage", ExternalID: filesystemID, Name: "local", Node: "lab",
		Status: "available", StorageFilesystem: "ext4", StorageVMStoreID: vmStoreID}
	writeStorage := func(at time.Time, records []agent.Resource, incomplete bool) {
		t.Helper()
		snapshot := agent.Snapshot{Capabilities: capabilities, Resources: records, StorageInventoryIncomplete: incomplete}
		must(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return saveResources(ctx, tx, host, at, snapshot) }))
	}
	storeDiskAt := func(at time.Time, counters agent.MetricCounters, queue int64) {
		t.Helper()
		io := counters.PhysicalDisks[diskID]
		io.QueueMillis = &queue
		datastore.Metrics = &agent.MetricCounters{Generation: counters.Generation, ClockMicros: counters.ClockMicros, DatastoreIO: &io}
		writeStorage(at, []agent.Resource{datastore}, false)
	}
	storeDiskAt(base.Add(-30*time.Second), first, 0)
	storeDiskAt(base, second, 45000)
	// A replacement can start with larger counters. Its source must still cut the interval.
	replacement := second
	replacement.ClockMicros += 30 * time.Second.Microseconds()
	after := second.PhysicalDisks[diskID]
	after.Source = strings.Repeat("e", 64)
	after.WriteOperations *= 2
	replacement.PhysicalDisks = map[string]agent.PhysicalDiskCounters{diskID: after}
	storeDiskAt(base.Add(30*time.Second), replacement, 90000)
	writeStorage(base.Add(time.Minute), nil, true)
	var datastoreID string
	must(db.QueryRow(ctx, "SELECT id::text FROM host_resources WHERE host_id=$1 AND kind='storage' AND present AND NOT observation_valid", host).Scan(&datastoreID))
	storageHistory, err := service.MetricHistory(ctx, owner, datastoreID, "1h")
	must(err)
	if !storageHistory.Stale || len(storageHistory.Points) != 1 {
		t.Fatalf("unexpected datastore history after incomplete inventory: %+v", storageHistory)
	}
	storagePoint := storageHistory.Points[0]
	assertMetric("datastore read IOPS", storagePoint.DiskReadIOPS, 2)
	assertMetric("datastore write throughput", storagePoint.DiskWriteBytesPS, 3072)
	assertMetric("datastore latency", storagePoint.DiskReadLatency, 7)
	assertMetric("datastore busy time", storagePoint.DiskBusyPercent, 30)
	assertMetric("datastore queue depth", storagePoint.DiskQueueDepth, 1.5)
	if _, err := service.MetricHistory(ctx, foreign, datastoreID, "1h"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign datastore history lookup returned %v", err)
	}
	datastore.Status, datastore.StorageVMStoreID, datastore.Metrics = "unavailable", "", nil
	writeStorage(base.Add(90*time.Second), []agent.Resource{datastore}, false)
	var retained string
	must(db.QueryRow(ctx, "SELECT observed_state->>'storageVMStoreId' FROM host_resources WHERE id=$1", datastoreID).Scan(&retained))
	if retained != vmStoreID {
		t.Fatalf("unmount lost the last confirmed VM placement identity: %q", retained)
	}
	datastore.Name = "renamed"
	writeStorage(base.Add(2*time.Minute), []agent.Resource{datastore}, false)
	var inherited bool
	must(db.QueryRow(ctx, "SELECT observed_state ? 'storageVMStoreId' FROM host_resources WHERE id=$1", datastoreID).Scan(&inherited))
	if inherited {
		t.Fatal("a different mount name inherited the previous VM placement identity")
	}

	const poolGUID = "18446744073709551615"
	const otherGUID = "1"
	capabilities.ZFS = &storage.ZFSInventory{State: "available", Pools: []storage.ZFSPool{
		{Name: "mirror", GUID: poolGUID, Health: "ONLINE"},
		{Name: "other", GUID: otherGUID, Health: "DEGRADED"},
	}}
	_, err = db.Exec(ctx, "UPDATE host_connections SET capabilities=$2 WHERE id=$1", host, capabilities)
	must(err)
	window := base.Add(6 * time.Minute)
	measuredPool := storage.ZFSPoolPerformance{ReadIOPS: 2, WriteIOPS: 4, ReadBytesPS: 2048, WriteBytesPS: 4096,
		ReadLatencyNS: 2000000, WriteLatencyNS: 4000000, PendingIO: 2, ActiveIO: 6}
	zfs := agent.MetricCounters{Generation: epoch, ClockMicros: 30000000, ZFSPerformance: &agent.ZFSPerformanceSample{
		ID: "c4c6ecdc-4c87-4a92-a668-da99338b310b", AgeMillis: 5000,
		Pools: map[string]storage.ZFSPoolPerformance{poolGUID: measuredPool, otherGUID: {ReadIOPS: 100}},
	}}
	store(window.Add(10*time.Second), zfs)
	zfs.ZFSPerformance.AgeMillis = 30000
	store(window.Add(35*time.Second), zfs)
	zfs.ZFSPerformance = &agent.ZFSPerformanceSample{ID: "458bc05a-04d9-4dcc-ae48-c30e90258766", AgeMillis: 30000,
		Pools: map[string]storage.ZFSPoolPerformance{poolGUID: {
			ReadIOPS: 6, WriteIOPS: 8, ReadBytesPS: 6144, WriteBytesPS: 8192, WriteLatencyNS: 8000000, PendingIO: 6, ActiveIO: 2,
		}},
	}
	store(window.Add(65*time.Second), zfs)
	poolHistory, err := service.ZFSPoolHistory(ctx, owner, host, poolGUID, "1h")
	must(err)
	if !poolHistory.Stale || len(poolHistory.Points) != 1 || !poolHistory.Points[0].At.Equal(window) {
		t.Fatalf("unexpected ZFS sample timestamps or freshness: %+v", poolHistory)
	}
	poolPoint := poolHistory.Points[0]
	assertMetric("pool read IOPS", poolPoint.DiskReadIOPS, 4)
	assertMetric("pool write throughput", poolPoint.DiskWriteBytesPS, 6144)
	assertMetric("pool read latency without an idle sample", poolPoint.DiskReadLatency, 2)
	assertMetric("pool write latency", poolPoint.DiskWriteLatency, 6)
	assertMetric("pool pending I/O", poolPoint.PoolPendingIO, 4)
	assertMetric("pool active I/O", poolPoint.PoolActiveIO, 4)
	otherHistory, err := service.ZFSPoolHistory(ctx, owner, host, otherGUID, "1h")
	must(err)
	if len(otherHistory.Points) != 1 {
		t.Fatalf("unexpected neighboring pool history: %+v", otherHistory)
	}
	assertMetric("neighboring pool read IOPS", otherHistory.Points[0].DiskReadIOPS, 100)
	if _, err := service.ZFSPoolHistory(ctx, foreign, host, poolGUID, "1h"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign ZFS pool lookup returned %v", err)
	}
	zfs.ZFSPerformance.ID = "fdc4b227-b720-426e-a935-b209f6bd67b6"
	store(now, zfs)
	_, err = db.Exec(ctx, `INSERT INTO resource_metric_samples(resource_id,bucket,observed_at,counters)
		VALUES ($1,$2,$2,$3)`, resource, now.Add(2*time.Hour), zfs)
	must(err)
	freshPool, err := service.ZFSPoolHistory(ctx, owner, host, poolGUID, "10m")
	must(err)
	if freshPool.Stale || freshPool.LastSampleAt == nil || !freshPool.LastSampleAt.Equal(now.Add(-30*time.Second)) {
		t.Fatalf("fresh pool history used the wrong sample time: %+v", freshPool)
	}
	_, err = db.Exec(ctx, "UPDATE host_connections SET status='unreachable' WHERE id=$1", host)
	must(err)
	offlinePool, err := service.ZFSPoolHistory(ctx, owner, host, poolGUID, "10m")
	must(err)
	if !offlinePool.Stale || len(offlinePool.Points) != len(freshPool.Points) {
		t.Fatalf("offline pool did not keep its samples with stale status: %+v", offlinePool)
	}
}

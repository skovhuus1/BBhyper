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
)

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
	first := agent.MetricCounters{Generation: epoch, ClockMicros: 30000000, MemoryBytes: &ram,
		CPU:     &agent.ProcessorCounters{Busy: 100, Total: 500, IOWait: &zeroWait},
		Disk:    &agent.ByteCounters{Source: diskSource, Input: 0, Output: 0},
		Network: &agent.ByteCounters{Source: netSource, Input: 0, Output: 0},
	}
	store(now.Add(-72*time.Hour), first)
	legacy := first
	legacy.ClockMicros = 1000000
	legacy.CPU = &agent.ProcessorCounters{Busy: 10, Total: 100}
	store(base.Add(-2*time.Minute), legacy)
	store(base.Add(-30*time.Second), first)
	second := agent.MetricCounters{Generation: epoch, ClockMicros: 60000000, MemoryBytes: &ram,
		CPU:     &agent.ProcessorCounters{Busy: 200, Total: 900, IOWait: &measuredWait},
		Disk:    &agent.ByteCounters{Source: diskSource, Input: 6000, Output: 9000},
		Network: &agent.ByteCounters{Source: netSource, Input: 12000, Output: 15000},
	}
	store(base, second)
	store(base.Add(time.Second), second)
	third := second
	third.ClockMicros += time.Minute.Microseconds()
	third.CPU = &agent.ProcessorCounters{Busy: 300, Total: 1200, IOWait: &measuredWait}
	store(base.Add(time.Minute), third)
	fourth := third
	fourth.ClockMicros += time.Minute.Microseconds()
	fourth.CPU = &agent.ProcessorCounters{Busy: 400, Total: 1500, IOWait: &decreasedWait}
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
}

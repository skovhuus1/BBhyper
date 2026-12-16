package inventory

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"virtualization-platform/backend/agent"
)

func TestVirtualHostAlerts(t *testing.T) {
	dir := os.Getenv("BBHYPER_VIRTUAL_READINGS")
	if dir == "" {
		t.Skip("requires separate QEMU hosts")
	}
	seenSubjects := make(map[string]string)
	for _, host := range []string{"BBHLAB-A", "BBHLAB-B"} {
		checkVirtualRates(t, dir, host)
		for _, phase := range []string{"before", "after", "recovered"} {
			raw, err := os.ReadFile(filepath.Join(dir, host+"-"+phase+".json"))
			var hw agent.HostHardware
			if err != nil || json.Unmarshal(raw, &hw) != nil || hw.Serial != host {
				t.Fatalf("missing reading %s %s %v", host, phase, err)
			}
			var snap agent.Snapshot
			snap.Capabilities.HostHardware = &hw
			want := host == "BBHLAB-A" && phase == "after"
			seen := 0
			inputs := 0
			members := 0
			for _, s := range hostSignals(host, snap, time.Now()) {
				if other := seenSubjects[s.Subject]; other != "" && other != host {
					t.Fatal("cross-host alert", s)
				}
				seenSubjects[s.Subject] = host
				if s.Kind == "disk.failed" {
					members++
					if s.Active != (want && s.Label == "md0 / nvme1n1") || s.Severity != "critical" {
						t.Fatalf("wrong RAID member %s %s %+v", host, phase, s)
					}
				}
				if (s.Kind == "host.mains" || s.Kind == "host.supply-missing") && s.Label == "fixture-input" {
					inputs++
					if s.Active != (host == "BBHLAB-B" && phase == "after") || s.Severity != "critical" {
						t.Fatalf("input %s %s %+v", host, phase, s)
					}
				}
				if s.Kind == "raid.degraded" {
					seen++
					if s.Active != want || s.Severity != "critical" {
						t.Fatalf("alarm %s %s %+v", host, phase, s)
					}
				}
			}
			if seen != 1 || inputs != 2 || members != 2 {
				t.Fatal("missing RAID or power signal", host, phase, seen, inputs, members)
			}
			t.Log(host, phase, "degraded", want)
		}
	}
}

// Use the production aggregation query over actual kernel counter deltas.
// The temporary table and the disposable PostgreSQL service are local to CI.
func checkVirtualRates(t *testing.T, dir, host string) {
	t.Helper()
	dsn := os.Getenv("BBHYPER_VIRTUAL_METRICS_DB")
	if dsn == "" {
		t.Fatal("missing virtual disk metrics database")
	}
	ctx := t.Context()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, "CREATE TEMP TABLE resource_metric_samples(resource_id text,bucket timestamptz,observed_at timestamptz,counters jsonb)")
	if err != nil {
		t.Fatal(err)
	}
	var samples [2]agent.MetricCounters
	baseline := time.Now().UTC().Truncate(time.Second)
	for i, phase := range []string{"baseline", "loaded"} {
		b, err := os.ReadFile(filepath.Join(dir, host+"-"+phase+".json"))
		if err != nil || json.Unmarshal(b, &samples[i]) != nil || len(samples[i].PhysicalDisks) != 2 {
			t.Fatal("invalid metric sample", host, phase, err)
		}
		at := baseline.Add(time.Duration(samples[i].ClockMicros-samples[0].ClockMicros) * time.Microsecond)
		if _, err = tx.Exec(ctx, "INSERT INTO resource_metric_samples VALUES($1,$2,$2,$3)", host, at, samples[i]); err != nil {
			t.Fatal(err)
		}
	}
	dt := float64(samples[1].ClockMicros-samples[0].ClockMicros) / 1e6
	if dt <= 0 || dt > 90 {
		t.Fatal("invalid interval", dt)
	}
	for id, old := range samples[0].PhysicalDisks {
		cur := samples[1].PhysicalDisks[id]
		ops := float64(cur.WriteOperations - old.WriteOperations)
		read := func() MetricHistory {
			h := MetricHistory{To: baseline.Add(2 * time.Minute)}
			if err := readDiskMetricPoints(ctx, tx, &h, host, baseline, time.Minute, baseline, &id); err != nil {
				t.Fatal(err)
			}
			return h
		}
		h := read()
		if ops <= 0 || len(h.Points) != 1 {
			t.Fatal("no disk activity", host, h)
		}
		point := h.Points[0]
		compare := func(value *float64, want float64) {
			if value == nil || math.Abs(*value-want) > 1e-8*math.Max(1, want) {
				t.Fatalf("unexpected rate %+v expected %g", point, want)
			}
		}
		compare(point.DiskWriteIOPS, ops/dt)
		compare(point.DiskWriteBytesPS, float64(cur.WriteBytes-old.WriteBytes)/dt)
		compare(point.DiskWriteLatency, float64(cur.WriteMillis-old.WriteMillis)/ops)
		t.Logf("%s %.1f write IOPS, %.0f B/s, %.3f ms", host, *point.DiskWriteIOPS, *point.DiskWriteBytesPS, *point.DiskWriteLatency)
		cur.Source = "replacement"
		samples[1].PhysicalDisks[id] = cur
		if _, err := tx.Exec(ctx, "UPDATE resource_metric_samples SET counters=$1 WHERE observed_at>$2", samples[1], baseline); err != nil {
			t.Fatal(err)
		}
		if len(read().Points) != 0 {
			t.Fatal("rate crossed replacement boundary")
		}
	}
}

package api

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/common/expfmt"
	"virtualization-platform/backend/inventory"
)

func TestMetricsExposition(t *testing.T) {
	cpu, memory, traffic := 25.0, 4_194_304.0, 500.0
	at := time.Unix(1_750_000_000, 0)
	wait := 12.5
	data := []inventory.ExportedResourceMetrics{
		{ResourceID: "host-resource", Kind: "host", HostID: "host-id", LastSampleAt: &at, Available: true,
			Values: inventory.MetricPoint{IOWaitPercent: &wait}},
		{ResourceID: "fresh-id", Kind: "vm", HostID: "host-id", LastSampleAt: &at, Available: true,
			Values: inventory.MetricPoint{CPUPercent: &cpu, MemoryBytes: &memory, SendBytesPS: &traffic}},
		{ResourceID: "stale-id", Kind: "vm", HostID: "host-id", LastSampleAt: &at},
	}
	for _, format := range []expfmt.Format{expfmt.FmtText, expfmt.FmtOpenMetrics_1_0_0} {
		t.Run(string(format), func(t *testing.T) {
			var body bytes.Buffer
			if err := encodeResourceMetrics(&body, format, data); err != nil {
				t.Fatal(err)
			}
			result := body.String()
			for _, want := range []string{
				`bbhyper_resource_cpu_iowait_ratio{host_id="host-id",resource_id="host-resource",resource_kind="host"} 0.125`,
				`bbhyper_resource_cpu_usage_ratio{host_id="host-id",resource_id="fresh-id",resource_kind="vm"} 0.25`,
				`bbhyper_resource_metrics_available{host_id="host-id",resource_id="stale-id",resource_kind="vm"} 0`,
				`bbhyper_resource_last_sample_timestamp_seconds{host_id="host-id",resource_id="stale-id",resource_kind="vm"}`,
			} {
				if !strings.Contains(result, want) {
					t.Errorf("missing series %s", want)
				}
			}
			if strings.Contains(result, `bbhyper_resource_cpu_usage_ratio{host_id="host-id",resource_id="stale-id"`) {
				t.Error("stale CPU usage was exposed as a current sample")
			}
			if strings.HasSuffix(result, "# EOF\n") != (format == expfmt.FmtOpenMetrics_1_0_0) {
				t.Fatal("wrong OpenMetrics termination")
			}
		})
	}
}

func TestScrapeBearerRejectsAmbiguousAuthorization(t *testing.T) {
	for _, test := range []struct {
		header []string
		want   string
	}{
		{nil, ""},
		{[]string{"Basic token"}, ""},
		{[]string{"Bearer first", "Bearer second"}, ""},
		{[]string{"bearer  token"}, "token"},
	} {
		if got := scrapeBearer(http.Header{"Authorization": test.header}); got != test.want {
			t.Errorf("authorization %q: got %q, wanted %q", test.header, got, test.want)
		}
	}
}

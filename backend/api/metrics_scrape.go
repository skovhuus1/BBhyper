package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/inventory"
)

func (s *Server) scrapeMetrics(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	organizationID, err := s.auth.MetricScrapeOrganization(ctx, scrapeBearer(r.Header))
	if errors.Is(err, auth.ErrMetricToken) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="BBHyper metrics"`)
		writeError(w, http.StatusUnauthorized, "metrics_token_required", "A valid metrics token is required.")
		return
	}
	if err != nil {
		s.internalError(w, "authorize metrics scrape", err)
		return
	}
	resources, err := s.inventory.ExportResourceMetrics(ctx, organizationID)
	if err != nil {
		s.internalError(w, "collect metrics for scrape", err)
		return
	}
	format := expfmt.NegotiateAccept(r.Header, expfmt.NewFormat(expfmt.TypeOpenMetrics), expfmt.NewFormat(expfmt.TypeTextPlain))
	var out bytes.Buffer
	if err := encodeResourceMetrics(&out, format, resources); err != nil {
		s.internalError(w, "encode metrics scrape", err)
		return
	}
	w.Header().Set("Content-Type", string(format))
	w.Header().Add("Vary", "Accept")
	_, _ = w.Write(out.Bytes())
}

func scrapeBearer(headers http.Header) string {
	values := headers.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	scheme, secret, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimLeft(secret, " ")
}

type exportGauge struct {
	name, help string
	value      func(inventory.ExportedResourceMetrics) *float64
}

var bbhyperGauges = []exportGauge{
	{"bbhyper_resource_metrics_available", "Whether this resource currently reports fresh metrics.", func(m inventory.ExportedResourceMetrics) *float64 {
		value := 0.0
		if m.Available {
			value = 1
		}
		return &value
	}},
	{"bbhyper_resource_last_sample_timestamp_seconds", "Unix timestamp of the most recent retained resource sample.", func(m inventory.ExportedResourceMetrics) *float64 {
		if m.LastSampleAt == nil {
			return nil
		}
		value := float64(m.LastSampleAt.UnixMicro()) / 1e6
		return &value
	}},
	{"bbhyper_resource_cpu_usage_ratio", "Fraction of available CPU time used over the most recent measured interval.", func(m inventory.ExportedResourceMetrics) *float64 {
		if m.Values.CPUPercent == nil {
			return nil
		}
		value := *m.Values.CPUPercent / 100
		return &value
	}},
	{"bbhyper_resource_cpu_iowait_ratio", "Fraction of CPU time waiting for I/O over the most recent measured interval.", func(m inventory.ExportedResourceMetrics) *float64 {
		if m.Values.IOWaitPercent == nil {
			return nil
		}
		value := *m.Values.IOWaitPercent / 100
		return &value
	}},
	{"bbhyper_resource_memory_used_bytes", "Measured memory usage in bytes. VM memory is measured in its host cgroup.", func(m inventory.ExportedResourceMetrics) *float64 {
		return m.Values.MemoryBytes
	}},
	{"bbhyper_resource_disk_read_bytes_per_second", "Disk bytes read per second over the most recent measured interval.", func(m inventory.ExportedResourceMetrics) *float64 {
		return m.Values.DiskReadBytesPS
	}},
	{"bbhyper_resource_disk_write_bytes_per_second", "Disk bytes written per second over the most recent measured interval.", func(m inventory.ExportedResourceMetrics) *float64 {
		return m.Values.DiskWriteBytesPS
	}},
	{"bbhyper_resource_network_receive_bytes_per_second", "Network bytes received per second over the most recent measured interval.", func(m inventory.ExportedResourceMetrics) *float64 {
		return m.Values.ReceiveBytesPS
	}},
	{"bbhyper_resource_network_send_bytes_per_second", "Network bytes sent per second over the most recent measured interval.", func(m inventory.ExportedResourceMetrics) *float64 {
		return m.Values.SendBytesPS
	}},
}

func encodeResourceMetrics(out *bytes.Buffer, format expfmt.Format, resources []inventory.ExportedResourceMetrics) error {
	hostLabel, resourceLabel, kindLabel := "host_id", "resource_id", "resource_kind"
	labels := make([][]*dto.LabelPair, len(resources))
	for i := range resources {
		resource := &resources[i]
		labels[i] = []*dto.LabelPair{
			{Name: &hostLabel, Value: &resource.HostID},
			{Name: &resourceLabel, Value: &resource.ResourceID},
			{Name: &kindLabel, Value: &resource.Kind},
		}
	}
	encoder := expfmt.NewEncoder(out, format)
	gaugeType := dto.MetricType_GAUGE
	for _, spec := range bbhyperGauges {
		family := dto.MetricFamily{Name: &spec.name, Help: &spec.help, Type: &gaugeType}
		for i, resource := range resources {
			if value := spec.value(resource); value != nil {
				family.Metric = append(family.Metric, &dto.Metric{Label: labels[i], Gauge: &dto.Gauge{Value: value}})
			}
		}
		if len(family.Metric) > 0 {
			if err := encoder.Encode(&family); err != nil {
				return fmt.Errorf("encode gauge %s: %w", spec.name, err)
			}
		}
	}
	if closer, ok := encoder.(expfmt.Closer); ok {
		return closer.Close()
	}
	return nil
}

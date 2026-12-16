package inventory

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/cluster-engine"
)

type hardwareSignal struct {
	Subject  string `json:"subject"`
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	Label    string `json:"label"`
	Active   bool   `json:"active"`
}

// Only positive observations open or resolve incidents. Missing sysfs files,
// partially scanned inventories and unknown SMART status preserve the last state.
func hostSignals(host string, snapshot agent.Snapshot, observed time.Time) []hardwareSignal {
	var signals []hardwareSignal
	add := func(kind, key, label, severity string, active bool) {
		hash := sha256.Sum256([]byte(host + "\x00" + kind + "\x00" + key))
		hash[6] = (hash[6] & 15) | 0x80
		hash[8] = (hash[8] & 63) | 0x80
		subject := fmt.Sprintf("%x-%x-%x-%x-%x", hash[:4], hash[4:6], hash[6:8], hash[8:10], hash[10:16])
		signals = append(signals, hardwareSignal{subject, kind, severity, label, active})
	}
	switch snapshot.QuorumState {
	case cluster.QuorumConfirmed, cluster.QuorumUnconfigured:
		add("quorum.unavailable", "quorum", "Quorum", "critical", false)
	case cluster.QuorumUnavailable, cluster.QuorumConfigurationError, cluster.QuorumAuthorizationDisabled:
		add("quorum.unavailable", "quorum", "Quorum", "critical", true)
	}
	if expiry := snapshot.AgentCertificateExpiresUnix; expiry > 0 {
		limit := time.Unix(expiry, 0).UTC()
		severity := "warning"
		if !limit.After(observed.Add(7 * 24 * time.Hour)) {
			severity = "critical"
		}
		add("host.certificate-expiry", "agent", "TLS "+limit.Format("2006-01-02"), severity, !limit.After(observed.Add(30*24*time.Hour)))
	}
	if h := snapshot.Capabilities.HostHardware; h != nil {
		if temp := h.CPUTemperature; temp != nil && (*temp >= 90 || *temp <= 85) {
			add("host.temperature", "cpu", "CPU", "warning", *temp >= 90)
		}
		for _, v := range h.Temperatures {
			if v.Fault != nil {
				add("host.thermal-fault", v.Name, v.Name, "warning", *v.Fault)
			}
			if v.Alarm != nil && (v.Fault == nil || !*v.Fault) {
				add("host.thermal-alarm", v.Name, v.Name, "critical", *v.Alarm)
			}
		}
		for _, fan := range h.Fans {
			add("host.fan", fan.Name, fan.Name, "warning", fan.Fault || fan.Alarm)
		}
		for _, sensor := range h.Power {
			if sensor.Alarm != nil {
				add("host.power-sensor", sensor.Name, sensor.Name, "critical", *sensor.Alarm)
			}
		}
		for _, v := range h.Supplies {
			if v.Present != nil {
				add("host.supply-missing", v.Name, v.Name, "critical", !*v.Present)
			}
			if fault := v.Failure(); fault != nil {
				add("host.supply-health", v.Name, v.Name+" / "+v.Health, "critical", *fault)
			}
		}
		for _, power := range h.Mains {
			add("host.mains", power.Name, power.Name, "critical", !power.Online)
		}
		for _, mc := range h.MemoryErrors {
			if mc.Corrected != nil {
				add("host.ecc-corrected", mc.Name, mc.Name, "warning", *mc.Corrected > 0)
			}
			if mc.Uncorrected != nil {
				add("host.ecc-uncorrected", mc.Name, mc.Name, "critical", *mc.Uncorrected > 0)
			}
		}
		for _, array := range h.RAID {
			add("raid.degraded", array.Name, array.Name, "critical", array.Degraded > 0 || array.State == "degraded" || array.State == "offline")
			for member, fault := range array.Members {
				add("disk.failed", array.Name+"\x00"+member, array.Name+" / "+member, "critical", fault)
			}
		}
	}
	if disks := snapshot.Disks; disks != nil {
		for _, disk := range disks.Devices {
			if disk.SlotFault != nil && disk.Slot != "" {
				add("disk.enclosure", disk.Slot, disk.Slot, "critical", *disk.SlotFault)
			}
			if disk.SMART != nil {
				add("disk.smart", disk.ID, disk.Device, "warning", !*disk.SMART)
			}
		}
	}
	if z := snapshot.Capabilities.ZFS; z != nil {
		for _, pool := range z.Pools {
			if pool.GUID == "" {
				continue
			}
			switch strings.ToUpper(pool.Health) {
			case "DEGRADED", "FAULTED", "UNAVAIL", "OFFLINE", "SUSPENDED":
				add("storage.pool-fault", pool.GUID, pool.Name, "critical", true)
			case "ONLINE":
				add("storage.pool-fault", pool.GUID, pool.Name, "critical", false)
			}
		}
	}
	return signals
}

func observeHardwareAlerts(ctx context.Context, tx pgx.Tx, host string, snapshot agent.Snapshot) error {
	signals := hostSignals(host, snapshot, time.Now())
	if len(signals) == 0 {
		return nil
	}
	// Reuse the same incident and outbox transaction as CPU and storage alerts.
	// Healthy devices with no open incident need no update.
	_, err := tx.Exec(ctx, `SELECT apply_alert_observation(h.organization_id,h.id,s.subject,s.kind,s.severity,h.name||' · '||s.label,s.active)
 FROM host_connections h CROSS JOIN jsonb_to_recordset($2::jsonb) AS s(subject uuid,kind text,severity text,label text,active boolean)
 WHERE h.id=$1 AND (s.active OR EXISTS(SELECT 1 FROM alerts a WHERE a.organization_id=h.organization_id AND a.kind=s.kind
 AND a.subject_id=s.subject AND a.resolved_at IS NULL))`, host, signals)
	return err
}

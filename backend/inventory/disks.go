package inventory

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
)

type HostDisks struct {
	HostID     string       `json:"hostId"`
	Host       string       `json:"host"`
	Datacenter string       `json:"datacenter"`
	ObservedAt *time.Time   `json:"observedAt"`
	Stale      bool         `json:"stale"`
	Devices    []agent.Disk `json:"devices"`
}

func (s *Service) PhysicalDisks(ctx context.Context, organizationID string) ([]HostDisks, error) {
	expiration := time.Now().Add(-agent.MaxDiskInventoryAge)
	rows, err := s.db.Query(ctx, `SELECT h.id::text,h.name,d.name,h.physical_disks_observed_at,
		(h.status<>'reachable' OR NOT h.physical_disks_current OR h.physical_disks_observed_at<$2),h.physical_disks
		FROM host_connections h JOIN datacenters d ON d.id=h.datacenter_id
		WHERE h.organization_id=$1 ORDER BY d.name,h.name,h.id`, organizationID, expiration)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (HostDisks, error) {
		var result HostDisks
		err := row.Scan(&result.HostID, &result.Host, &result.Datacenter, &result.ObservedAt, &result.Stale, &result.Devices)
		if result.Devices == nil {
			result.Devices = []agent.Disk{}
		}
		if result.Stale {
			for i := range result.Devices {
				result.Devices[i].SMART = nil
				result.Devices[i].SlotFault = nil
			}
		}
		return result, err
	})
}

func saveDisks(ctx context.Context, tx pgx.Tx, hostID string, observed time.Time, disks *agent.DiskInventory) error {
	if disks == nil {
		_, err := tx.Exec(ctx, `UPDATE host_connections SET physical_disks_current=false
			WHERE id=$1 AND physical_disks_current`, hostID)
		return err
	}
	sampledAt := observed.Add(-time.Duration(disks.AgeSeconds) * time.Second)
	_, err := tx.Exec(ctx, `UPDATE host_connections SET physical_disks=$2,physical_disks_observed_at=$3,
		physical_disks_sample_id=$4,physical_disks_current=true WHERE id=$1
		AND (physical_disks_sample_id IS DISTINCT FROM $4 OR NOT physical_disks_current)`,
		hostID, disks.Devices, sampledAt, disks.SampleID)
	return err
}

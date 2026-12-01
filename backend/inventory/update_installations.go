package inventory

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/update-engine"
)

type UpdateInstallation struct {
	update.NodeInstallReceipt
	HostID     string    `json:"hostId"`
	Host       string    `json:"host"`
	Kernel     string    `json:"kernel"`
	ObservedAt time.Time `json:"observedAt"`
}

func (s *Service) UpdateInstallations(ctx context.Context, organizationID string) ([]UpdateInstallation, error) {
	rows, err := s.db.Query(ctx, `SELECT h.id::text,h.name,i.plan_id,i.manifest_id,i.channel,
		i.previous_version,i.version,i.kernel,i.observed_at
		FROM host_connections h JOIN host_update_installations i ON i.host_id=h.id
		WHERE h.organization_id=$1 ORDER BY i.observed_at DESC,i.host_id,i.plan_id LIMIT 30`, organizationID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (UpdateInstallation, error) {
		var result UpdateInstallation
		err := row.Scan(&result.HostID, &result.Host, &result.PlanID, &result.ManifestID, &result.Channel,
			&result.PreviousVersion, &result.Version, &result.Kernel, &result.ObservedAt)
		return result, err
	})
}

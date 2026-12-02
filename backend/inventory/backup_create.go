package inventory

import (
	"context"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backup-engine"
)

type BackupVM struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Revision string `json:"revision"`
}

func (s *Service) BackupSourceVMs(ctx context.Context, org, host string, includeActive bool) ([]BackupVM, error) {
	rows, err := s.db.Query(ctx, `SELECT r.external_id,r.observed_state->>'name',r.observed_state->>'configurationRevision'
		FROM host_resources r JOIN host_connections h ON h.id=r.host_id
		WHERE h.organization_id=$1 AND h.id=$2 AND h.status='reachable' AND h.capabilities @> '{"vmBackup":true}'
			AND r.kind='vm' AND r.present AND r.observation_valid AND ($3 OR r.observed_state->>'status'='stopped')
			AND r.observed_state->>'configurationRevision' ~ '^[0-9a-f]{64}$'
		ORDER BY r.observed_state->>'name',r.external_id`, org, host, includeActive)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]BackupVM, 0), rows, func(row pgx.CollectableRow) (BackupVM, error) {
		var vm BackupVM
		err := row.Scan(&vm.ID, &vm.Name, &vm.Revision)
		return vm, err
	})
}

func (s *Service) CreateBackup(ctx context.Context, organization, host, job string, input backup.CreationRequest) (backup.CreationStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.CreationStatus{}, err
	}
	defer client.Close()
	return client.CreateBackup(ctx, expected, job, input)
}

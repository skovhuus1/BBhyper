package inventory

import (
	"context"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/compute-engine"
)

func (s *Service) FilesystemSnapshotSources(ctx context.Context, organization, host string) ([]BackupVM, error) {
	rows, err := s.db.Query(ctx, `SELECT r.external_id,r.observed_state->>'name',r.observed_state->>'configurationRevision'
		FROM host_resources r JOIN host_connections h ON h.id=r.host_id
		WHERE h.organization_id=$1 AND h.id=$2 AND h.status='reachable' AND h.capabilities @> '{"vmFilesystemSnapshots":true}'
			AND r.kind='vm' AND r.present AND r.observation_valid AND r.observed_state @> '{"guestAgentEnabled":true}'
			AND COALESCE(r.observed_state->>'systemDiskZfsPoolGuid','')=''
			AND COALESCE(r.observed_state->'dataDisks','[]'::jsonb) IN ('[]'::jsonb,'null'::jsonb)
			AND r.observed_state->>'configurationRevision' ~ '^[0-9a-f]{64}$'
		ORDER BY r.observed_state->>'name',r.external_id`, organization, host)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]BackupVM, 0), rows, func(row pgx.CollectableRow) (BackupVM, error) {
		var vm BackupVM
		err := row.Scan(&vm.ID, &vm.Name, &vm.Revision)
		return vm, err
	})
}

func (s *Service) FilesystemSnapshot(ctx context.Context, organization, host, job string, input compute.FilesystemSnapshotRequest) (compute.FilesystemSnapshotStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.FilesystemSnapshotStatus{}, err
	}
	defer client.Close()
	return client.FilesystemSnapshot(ctx, expected, job, input)
}

func (s *Service) RestoreFilesystemSnapshot(ctx context.Context, organization, host string, input compute.FilesystemSnapshotRestoreRequest) (compute.FilesystemSnapshotRestoreStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.FilesystemSnapshotRestoreStatus{}, err
	}
	defer client.Close()
	result, err := client.RestoreFilesystemSnapshot(ctx, expected, input)
	if err == nil && result.State == "completed" {
		s.refreshAfterOperation(ctx, organization, host)
	}
	return result, err
}

func (s *Service) FilesystemSnapshotCatalog(ctx context.Context, organization, host string, query compute.FilesystemSnapshotCatalogQuery) (compute.FilesystemSnapshotCatalog, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return compute.FilesystemSnapshotCatalog{}, err
	}
	defer client.Close()
	return client.FilesystemSnapshotCatalog(ctx, expected, query)
}

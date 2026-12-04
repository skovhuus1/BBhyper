package jobs

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/compute-engine"
)

type FilesystemSnapshotGeneration struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	FinishedAt time.Time `json:"finishedAt"`
}

type FilesystemSnapshotGenerations struct {
	SourceRevision string                         `json:"sourceRevision"`
	SourceState    string                         `json:"sourceState"`
	RestoreCapable bool                           `json:"restoreCapable"`
	Generations    []FilesystemSnapshotGeneration `json:"generations"`
}

func (s *Service) FilesystemSnapshotGenerations(ctx context.Context, org, host, vm string) (FilesystemSnapshotGenerations, error) {
	if !agent.ValidID(host) || !agent.ValidID(vm) {
		return FilesystemSnapshotGenerations{}, ErrInvalid
	}
	interval, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	query := compute.FilesystemSnapshotCatalogQuery{VMID: vm}
	err := s.db.QueryRow(interval, `SELECT id::text FROM filesystem_snapshot_plans
		WHERE organization_id=$1 AND host_id=$2 AND vm_id=$3`, org, host, vm).Scan(&query.PlanID)
	if errors.Is(err, pgx.ErrNoRows) {
		return FilesystemSnapshotGenerations{}, ErrNotFound
	}
	if err != nil {
		return FilesystemSnapshotGenerations{}, err
	}
	unavailable := agent.VMError{Code: "snapshot_restore_unavailable"}
	if s.snapshotCatalog == nil {
		return FilesystemSnapshotGenerations{}, unavailable
	}
	catalog, err := s.snapshotCatalog(interval, org, host, query)
	if err != nil {
		var response *agent.HTTPError
		if errors.As(err, &response) && response.Status == http.StatusNotFound {
			err = unavailable
		}
		return FilesystemSnapshotGenerations{}, err
	}
	if !catalog.Valid(query) {
		return FilesystemSnapshotGenerations{}, agent.ErrProtocol
	}
	result := FilesystemSnapshotGenerations{SourceRevision: catalog.SourceRevision, SourceState: catalog.SourceState,
		RestoreCapable: catalog.RestoreCapable, Generations: []FilesystemSnapshotGeneration{}}
	if len(catalog.Generations) == 0 {
		return result, nil
	}
	rows, err := s.db.Query(interval, `SELECT j.id::text,j.request,j.result,j.finished_at FROM jobs j
		JOIN unnest($6::text[]) WITH ORDINALITY AS retained(id,position) ON j.id=retained.id::uuid
		WHERE j.organization_id=$1 AND j.host_id=$2 AND j.kind=$3 AND j.status='completed' AND j.finished_at IS NOT NULL
		AND j.request->>'vmId'=$4 AND j.request->>'planId'=$5 ORDER BY retained.position`,
		org, host, FilesystemSnapshot, vm, query.PlanID, catalog.Generations)
	if err != nil {
		return FilesystemSnapshotGenerations{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var item FilesystemSnapshotGeneration
		var request, receipt []byte
		if err := rows.Scan(&item.ID, &request, &receipt, &item.FinishedAt); err != nil {
			return FilesystemSnapshotGenerations{}, err
		}
		capture, err := decodeFilesystemSnapshotCapture(item.ID, request, receipt)
		if err != nil {
			return FilesystemSnapshotGenerations{}, err
		}
		item.Name = capture.Snapshot
		result.Generations = append(result.Generations, item)
	}
	return result, rows.Err()
}

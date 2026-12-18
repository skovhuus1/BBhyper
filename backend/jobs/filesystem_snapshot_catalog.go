package jobs

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/compute-engine"
)

type FilesystemSnapshotGeneration struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	FinishedAt time.Time `json:"finishedAt"`
	Location   string    `json:"location"`
	Manual     bool      `json:"manual,omitempty"`
}

type FilesystemSnapshotGenerations struct {
	HasDataDisks   bool                           `json:"hasDataDisks,omitempty"`
	ReplaceCapable bool                           `json:"replaceCapable,omitempty"`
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
	return s.readFilesystemSnapshotGenerations(interval, org, host, query)
}

func (s *Service) VMFilesystemSnapshots(ctx context.Context, org, host, vm string) (FilesystemSnapshotGenerations, error) {
	if !agent.ValidID(host) || !agent.ValidID(vm) {
		return FilesystemSnapshotGenerations{}, ErrInvalid
	}
	interval, stop := context.WithTimeout(ctx, 25*time.Second)
	defer stop()
	var plan string
	err := s.db.QueryRow(interval, `SELECT id::text FROM filesystem_snapshot_plans
		WHERE organization_id=$1 AND host_id=$2 AND vm_id=$3`, org, host, vm).Scan(&plan)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return FilesystemSnapshotGenerations{}, err
	}
	manual, err := s.readFilesystemSnapshotGenerations(interval, org, host,
		compute.FilesystemSnapshotCatalogQuery{VMID: vm, PlanID: vm})
	if err != nil || plan == "" || plan == vm {
		return manual, err
	}
	scheduled, err := s.readFilesystemSnapshotGenerations(interval, org, host,
		compute.FilesystemSnapshotCatalogQuery{VMID: vm, PlanID: plan})
	if err != nil {
		return FilesystemSnapshotGenerations{}, err
	}
	// Both readings must describe the same VM state to authorize a restore.
	if manual.SourceRevision != scheduled.SourceRevision || manual.SourceState != scheduled.SourceState {
		return FilesystemSnapshotGenerations{}, agent.VMError{Code: "snapshot_restore_source_changed"}
	}
	manual.HasDataDisks = manual.HasDataDisks || scheduled.HasDataDisks
	manual.RestoreCapable = !manual.HasDataDisks && (manual.RestoreCapable || scheduled.RestoreCapable)
	manual.ReplaceCapable = manual.RestoreCapable && (manual.ReplaceCapable || scheduled.ReplaceCapable)
	manual.Generations = append(manual.Generations, scheduled.Generations...)
	sort.SliceStable(manual.Generations, func(i, j int) bool {
		return manual.Generations[i].FinishedAt.After(manual.Generations[j].FinishedAt)
	})
	return manual, nil
}

func (s *Service) readFilesystemSnapshotGenerations(ctx context.Context, org, host string, query compute.FilesystemSnapshotCatalogQuery) (FilesystemSnapshotGenerations, error) {
	unavailable := agent.VMError{Code: "snapshot_restore_unavailable"}
	if s.snapshotCatalog == nil {
		return FilesystemSnapshotGenerations{}, unavailable
	}
	catalog, err := s.snapshotCatalog(ctx, org, host, query)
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
		ReplaceCapable: catalog.ReplaceCapable, RestoreCapable: catalog.RestoreCapable, Generations: []FilesystemSnapshotGeneration{}}
	if len(catalog.Generations) == 0 {
		return result, nil
	}
	// Older agents can report a retained system snapshot as restorable even
	// when the VM has acquired data disks. Keep the generations visible.
	err = s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM host_resources r
		JOIN host_connections h ON h.id=r.host_id
		WHERE h.organization_id=$1 AND h.id=$2 AND r.kind='vm' AND r.external_id=$3
			AND r.present AND r.observation_valid AND COALESCE(r.observed_state->'dataDisks','[]'::jsonb)
				NOT IN ('[]'::jsonb,'null'::jsonb))`, org, host, query.VMID).Scan(&result.HasDataDisks)
	if err != nil {
		return FilesystemSnapshotGenerations{}, err
	}
	if result.HasDataDisks {
		result.RestoreCapable, result.ReplaceCapable = false, false
	}
	rows, err := s.db.Query(ctx, `SELECT j.id::text,j.request,j.result,j.finished_at FROM jobs j
		JOIN unnest($6::text[]) WITH ORDINALITY AS retained(id,position) ON j.id=retained.id::uuid
		WHERE j.organization_id=$1 AND j.host_id=$2 AND j.kind=$3 AND j.status='completed' AND j.finished_at IS NOT NULL
		AND j.request->>'vmId'=$4 AND j.request->>'planId'=$5 ORDER BY retained.position`,
		org, host, FilesystemSnapshot, query.VMID, query.PlanID, catalog.Generations)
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
		item.Location = "local"
		item.Manual = capture.PlanID == capture.VMID && capture.Keep == compute.MaxFilesystemSnapshotGenerations
		result.Generations = append(result.Generations, item)
	}
	return result, rows.Err()
}

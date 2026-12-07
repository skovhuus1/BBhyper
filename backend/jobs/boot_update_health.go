package jobs

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/storage-engine"
	"virtualization-platform/update-engine"
)

type BootUpdatePoolBaseline struct {
	GUID         string `json:"guid"`
	Name         string `json:"name"`
	VdevFailures uint8  `json:"vdevFailures"`
}

type BootUpdateHealthBaseline struct {
	BootID       string                   `json:"bootId"`
	Kernel       string                   `json:"kernel"`
	Role         string                   `json:"role"`
	StorageState string                   `json:"storageState"`
	Pools        []BootUpdatePoolBaseline `json:"pools"`
}

type BootUpdateHealthTarget struct {
	HostID    string
	AgentID   string
	Clustered bool
	JobStatus string
	Request   BootUpdateRequest
	Prepared  *update.NodePreview
	Baseline  *BootUpdateHealthBaseline
}

func bootHealthBaseline(boot, kernel string, capabilities agent.Capabilities) BootUpdateHealthBaseline {
	result := BootUpdateHealthBaseline{BootID: boot, Kernel: kernel, Role: capabilities.InstallationRole,
		Pools: []BootUpdatePoolBaseline{}}
	if zfs := capabilities.ZFS; zfs != nil && zfs.Valid() {
		result.StorageState = zfs.State
		for _, pool := range zfs.Pools {
			if !storage.ValidZFSGUID(pool.GUID) {
				result.StorageState = ""
				continue
			}
			record := BootUpdatePoolBaseline{GUID: pool.GUID, Name: pool.Name}
			if pool.VMPlacement != nil {
				record.VdevFailures = pool.VMPlacement.VdevFailures
			}
			result.Pools = append(result.Pools, record)
		}
	}
	slices.SortFunc(result.Pools, func(a, b BootUpdatePoolBaseline) int { return strings.Compare(a.GUID, b.GUID) })
	return result
}

func (s *Service) BootUpdateHealthTarget(ctx context.Context, org, id string) (BootUpdateHealthTarget, error) {
	var target BootUpdateHealthTarget
	if !agent.ValidID(id) {
		return target, ErrNotFound
	}
	err := s.db.QueryRow(ctx, `SELECT h.id::text,h.agent_id::text,h.cluster_id IS NOT NULL,
		j.status,j.request,j.boot_health_baseline,prepared.result
		FROM jobs j JOIN host_connections h ON h.id=j.host_id AND h.organization_id=j.organization_id
		LEFT JOIN LATERAL (
			SELECT result FROM jobs p WHERE p.host_id=h.id AND p.organization_id=h.organization_id AND p.kind=$4
			AND p.status='completed' AND p.result->>'planId'=j.request->>'planId'
			AND (NULLIF(j.request->>'sourceJobId','') IS NULL OR p.id::text=j.request->>'sourceJobId')
			ORDER BY p.finished_at DESC,p.id LIMIT 1
		) prepared ON true
		WHERE j.organization_id=$1 AND j.id=$2 AND j.kind=$3 AND j.request->>'action'='reboot'`, org, id, BootUpdate, PrepareUpdate).
		Scan(&target.HostID, &target.AgentID, &target.Clustered, &target.JobStatus, &target.Request,
			&target.Baseline, &target.Prepared)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!target.Request.Valid() || target.Request.OperationID != id)) {
		return BootUpdateHealthTarget{}, ErrNotFound
	}
	return target, err
}

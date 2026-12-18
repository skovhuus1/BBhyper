package jobs

import (
	"context"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
)

// Each failed attempt has its own alert. Acknowledging one must never alter
// the job's actual status or suppress a new failure after retry.
type DashboardJob struct {
	Job
	ReviewAlertID string `json:"reviewAlertId,omitempty"`
}

type DashboardPage struct {
	Recent   []DashboardJob `json:"recent"`
	Reviews  []DashboardJob `json:"reviews"`
	Total    int            `json:"total"`
	Page     int            `json:"page"`
	PageSize int            `json:"pageSize"`
}

// Older clients expect an array. Include open incidents even when the
// corresponding job is outside the window of recent jobs.
func (s *Service) Dashboard(ctx context.Context, org string) ([]DashboardJob, error) {
	data, err := s.JobDashboard(ctx, org, "all", "", "", 0)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	for _, j := range data.Recent {
		seen[j.ID] = true
	}
	for _, j := range data.Reviews {
		if !seen[j.ID] {
			data.Recent = append(data.Recent, j)
		}
	}
	return data.Recent, nil
}

const reviewID = `(SELECT a.id::text FROM alerts a
	WHERE a.organization_id=jobs.organization_id AND a.kind='job.failed'
	AND a.subject_id=jobs.id AND a.resolved_at IS NULL
	AND a.acknowledged_at IS NULL AND jobs.status IN ('failed','recovery_required'))`
const dashboardScope = ` FROM jobs WHERE organization_id=$1 AND starts_with(kind,$3::text)
	AND ($2::text[] IS NULL OR host_id::text=ANY($2) OR
	(kind='vm.replica.network-check' AND jsonb_exists_any(request->'destinationHosts',$2)))`
const reviewScope = dashboardScope + ` AND status IN ('failed','recovery_required') AND ` + reviewID + ` IS NOT NULL`

// Use one database snapshot for both lists, the count and host membership.
// Acknowledging the last incident on a page moves back to the last valid page.
func (s *Service) JobDashboard(ctx context.Context, org, scope, target, prefix string, page int) (DashboardPage, error) {
	if page < 0 || (prefix != "" && prefix != "network.") {
		return DashboardPage{}, ErrInvalid
	}
	switch scope {
	case "all":
		if target != "" {
			return DashboardPage{}, ErrInvalid
		}
	case "datacenter", "cluster", "host":
		if !agent.ValidID(target) {
			return DashboardPage{}, ErrInvalid
		}
	default:
		return DashboardPage{}, ErrInvalid
	}
	out := DashboardPage{PageSize: 30}
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var hosts []string
		if scope != "all" {
			rows, err := tx.Query(ctx, `SELECT id::text FROM host_connections WHERE organization_id=$1
			AND CASE $2::text WHEN 'datacenter' THEN datacenter_id WHEN 'cluster' THEN cluster_id ELSE id END=$3::uuid`, org, scope, target)
			if err != nil {
				return err
			}
			hosts, err = pgx.AppendRows(make([]string, 0), rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
		}
		if err := tx.QueryRow(ctx, `SELECT count(*)`+reviewScope, org, hosts, prefix).Scan(&out.Total); err != nil {
			return err
		}
		out.Page = min(page, max(0, out.Total-1)/out.PageSize)
		list := func(reviews bool, offset int) ([]DashboardJob, error) {
			query := `SELECT ` + columns + `,COALESCE(` + reviewID + `,'')`
			if reviews {
				query += reviewScope
			} else {
				query += dashboardScope
			}
			rows, err := tx.Query(ctx, query+` ORDER BY created_at DESC,id LIMIT $4 OFFSET $5`, org, hosts, prefix, out.PageSize, offset)
			if err != nil {
				return nil, err
			}
			return pgx.AppendRows(make([]DashboardJob, 0), rows, func(row pgx.CollectableRow) (DashboardJob, error) {
				var j DashboardJob
				err := row.Scan(append(j.destinations(), &j.ReviewAlertID)...)
				return j, err
			})
		}
		var err error
		out.Recent, err = list(false, 0)
		if err != nil {
			return err
		}
		out.Reviews, err = list(true, out.Page*out.PageSize)
		return err
	})
	return out, err
}

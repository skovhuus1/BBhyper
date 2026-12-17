package jobs

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Each failed attempt has its own alert. Acknowledging one must never alter
// the job's actual status or suppress a new failure after retry.
type DashboardJob struct {
	Job
	ReviewAlertID string `json:"reviewAlertId,omitempty"`
}

func (s *Service) Dashboard(ctx context.Context, org string) ([]DashboardJob, error) {
	rows, err := s.db.Query(ctx, `SELECT `+columns+`,
    COALESCE((SELECT a.id::text FROM alerts a
        WHERE a.organization_id=jobs.organization_id AND a.kind='job.failed'
        AND a.subject_id=jobs.id AND a.resolved_at IS NULL
        AND a.acknowledged_at IS NULL AND jobs.status IN ('failed','recovery_required')), '')
    FROM jobs WHERE organization_id=$1 ORDER BY created_at DESC,id LIMIT 30`, org)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]DashboardJob, 0), rows, func(row pgx.CollectableRow) (DashboardJob, error) {
		var j DashboardJob
		err := row.Scan(append(j.destinations(), &j.ReviewAlertID)...)
		return j, err
	})
}

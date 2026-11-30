package jobs

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

var (
	ErrInvalid  = errors.New("invalid request")
	ErrNotFound = errors.New("job or host not found")
	ErrConflict = errors.New("job identifier already used")
)

type Job struct {
	ID             string          `json:"id"`
	OrganizationID string          `json:"-"`
	ActorID        string          `json:"actorId"`
	HostID         string          `json:"hostId"`
	Request        agent.VMRequest `json:"request"`
	Status         string          `json:"status"`
	Result         *agent.VMResult `json:"result,omitempty"`
	ErrorCode      string          `json:"errorCode,omitempty"`
	Attempts       int             `json:"attempts"`
	CreatedAt      time.Time       `json:"createdAt"`
	StartedAt      *time.Time      `json:"startedAt,omitempty"`
	FinishedAt     *time.Time      `json:"finishedAt,omitempty"`
}

type Event struct {
	Status string    `json:"status"`
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at"`
}

type Detail struct {
	Job
	Events []Event `json:"events"`
}

type Service struct {
	db       *pgxpool.Pool
	createVM func(context.Context, string, string, string, agent.VMRequest) (agent.VMResult, error)
}

func New(db *pgxpool.Pool, createVM func(context.Context, string, string, string, agent.VMRequest) (agent.VMResult, error)) *Service {
	return &Service{db: db, createVM: createVM}
}

const columns = `id::text,organization_id::text,actor_id::text,host_id::text,request,status,result,error_code,
	attempts,created_at,started_at,finished_at`

func (j *Job) destinations() []any {
	return []any{&j.ID, &j.OrganizationID, &j.ActorID, &j.HostID, &j.Request, &j.Status, &j.Result,
		&j.ErrorCode, &j.Attempts, &j.CreatedAt, &j.StartedAt, &j.FinishedAt}
}

func (s *Service) SubmitVM(ctx context.Context, actor auth.User, hostID, id string, request agent.VMRequest) (Job, error) {
	request.Name = strings.TrimSpace(request.Name)
	if !agent.ValidID(hostID) || request.Definition(id).Validate() != nil {
		return Job{}, ErrInvalid
	}
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var hostExists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM host_connections
			WHERE id=$1 AND organization_id=$2)`, hostID, actor.OrganizationID).Scan(&hostExists); err != nil {
			return err
		}
		if !hostExists {
			return ErrNotFound
		}
		result, err := tx.Exec(ctx, `INSERT INTO jobs (id,organization_id,actor_id,host_id,kind,request)
			VALUES ($1,$2,$3,$4,'vm.create',$5) ON CONFLICT (id) DO NOTHING`, id, actor.OrganizationID, actor.ID, hostID, request)
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT `+columns+` FROM jobs WHERE id=$1 AND organization_id=$2 AND kind='vm.create'`,
			id, actor.OrganizationID).Scan(job.destinations()...); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrConflict
			}
			return err
		}
		if job.ActorID != actor.ID || job.HostID != hostID || job.Request != request {
			return ErrConflict
		}
		if result.RowsAffected() == 0 {
			return nil
		}
		if err := event(ctx, tx, id, "queued", ""); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'vm.create','queued')`, actor.OrganizationID, actor.ID, id)
		return err
	})
	return job, err
}

func (s *Service) List(ctx context.Context, organizationID string) ([]Job, error) {
	rows, err := s.db.Query(ctx, `SELECT `+columns+` FROM jobs
		WHERE organization_id=$1 AND kind='vm.create' ORDER BY created_at DESC,id LIMIT 30`, organizationID)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]Job, 0), rows, func(row pgx.CollectableRow) (Job, error) {
		var job Job
		err := row.Scan(job.destinations()...)
		return job, err
	})
}

func (s *Service) Get(ctx context.Context, organizationID, id string) (Detail, error) {
	if !agent.ValidID(id) {
		return Detail{}, ErrNotFound
	}
	var detail Detail
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT `+columns+` FROM jobs
			WHERE id=$1 AND organization_id=$2 AND kind='vm.create'`, id, organizationID).Scan(detail.destinations()...); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		rows, err := tx.Query(ctx, `SELECT status,detail,occurred_at FROM job_events WHERE job_id=$1 ORDER BY sequence`, id)
		if err != nil {
			return err
		}
		detail.Events, err = pgx.AppendRows(make([]Event, 0), rows, func(row pgx.CollectableRow) (Event, error) {
			var entry Event
			err := row.Scan(&entry.Status, &entry.Detail, &entry.At)
			return entry, err
		})
		return err
	})
	return detail, err
}

func event(ctx context.Context, tx pgx.Tx, id, status, detail string) error {
	_, err := tx.Exec(ctx, "INSERT INTO job_events (job_id,status,detail) VALUES ($1,$2,$3)", id, status, detail)
	return err
}

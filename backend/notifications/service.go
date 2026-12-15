package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/secrets"
)

var (
	ErrInput    = errors.New("invalid notification settings")
	ErrMissing  = errors.New("notification entry not found")
	ErrNameUsed = errors.New("notification channel name is already in use")
)

type Service struct {
	db        *pgxpool.Pool
	vault     *secrets.Vault
	transport deliveryTransport
}

func New(db *pgxpool.Pool, vault *secrets.Vault, privateRelay string) *Service {
	return &Service{db: db, vault: vault, transport: newTransport(privateRelay)}
}

type Alert struct {
	JobErrorCode   string     `json:"jobErrorCode,omitempty"`
	ID             string     `json:"id"`
	HostID         string     `json:"hostId"`
	SubjectID      string     `json:"subjectId"`
	Kind           string     `json:"kind"`
	Severity       string     `json:"severity"`
	Source         string     `json:"source"`
	FirstSeen      time.Time  `json:"firstSeen"`
	LastSeen       time.Time  `json:"lastSeen"`
	Observations   int64      `json:"observations"`
	AcknowledgedAt *time.Time `json:"acknowledgedAt"`
	ResolvedAt     *time.Time `json:"resolvedAt"`
	Suppressed     bool       `json:"suppressed"`
	Pending        int        `json:"pending"`
	Delivered      int        `json:"delivered"`
	Failed         int        `json:"failed"`
}

type InboxAlert struct {
	JobErrorCode string    `json:"jobErrorCode,omitempty"`
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	Severity     string    `json:"severity"`
	Source       string    `json:"source"`
	FirstSeen    time.Time `json:"firstSeen"`
}

type Inbox struct {
	Alerts   []InboxAlert `json:"alerts"`
	Total    int          `json:"total"`
	Critical int          `json:"critical"`
}

// Resolved incidents must never display a later attempt's error. Expose only
// the structured code, not a job request, result or host log.
const currentJobError = `COALESCE((SELECT j.error_code FROM jobs j
	WHERE a.kind='job.failed' AND a.resolved_at IS NULL AND j.organization_id=a.organization_id
	AND j.id=a.subject_id AND j.kind=a.source_name AND j.status IN ('failed','recovery_required')), '')`

func (s *Service) Inbox(ctx context.Context, org string) (Inbox, error) {
	inbox := Inbox{Alerts: []InboxAlert{}}
	rows, err := s.db.Query(ctx, `SELECT id::text,kind,severity,source_name,first_seen,
		count(*) OVER (),count(*) FILTER (WHERE severity='critical') OVER (),`+currentJobError+`
		FROM alerts a WHERE organization_id=$1 AND resolved_at IS NULL AND acknowledged_at IS NULL
		ORDER BY (severity='critical') DESC,first_seen DESC,id DESC LIMIT 50`, org)
	if err != nil {
		return Inbox{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var alert InboxAlert
		if err := rows.Scan(&alert.ID, &alert.Kind, &alert.Severity, &alert.Source, &alert.FirstSeen, &inbox.Total, &inbox.Critical, &alert.JobErrorCode); err != nil {
			return Inbox{}, err
		}
		inbox.Alerts = append(inbox.Alerts, alert)
	}
	return inbox, rows.Err()
}

const activeMaintenance = `m.organization_id=a.organization_id AND m.cancelled_at IS NULL
	AND m.starts_at<=now() AND m.ends_at>now() AND (m.host_id IS NULL OR m.host_id=a.host_id)`

func (s *Service) ListAlerts(ctx context.Context, org, before string, history bool) ([]Alert, string, error) {
	const page = 50
	var cursor *string
	if before != "" {
		if !agent.ValidID(before) {
			return nil, "", ErrInput
		}
		cursor = &before
	}
	rows, err := s.db.Query(ctx, `SELECT a.id::text,COALESCE(a.host_id::text,''),a.subject_id::text,a.kind,a.severity,a.source_name,
		a.first_seen,a.last_seen,a.observations,a.acknowledged_at,a.resolved_at,
		a.resolved_at IS NULL AND EXISTS (SELECT 1 FROM notification_maintenance m WHERE `+activeMaintenance+`),
		d.pending,d.delivered,d.failed,`+currentJobError+`
		FROM (
			SELECT * FROM alerts WHERE organization_id=$1 AND (resolved_at IS NOT NULL)=$2
			AND ($3::uuid IS NULL OR (first_seen,id)<(SELECT first_seen,id FROM alerts WHERE organization_id=$1 AND id=$3))
			ORDER BY first_seen DESC,id DESC LIMIT $4
		) a
		CROSS JOIN LATERAL (
			SELECT count(*) FILTER (WHERE status IN ('queued','retrying','running')) AS pending,
				count(*) FILTER (WHERE status='delivered') AS delivered,
				count(*) FILTER (WHERE status='failed') AS failed
			FROM notification_deliveries WHERE alert_id=a.id
		) d ORDER BY a.first_seen DESC,a.id DESC`, org, history, cursor, page+1)
	if err != nil {
		return nil, "", err
	}
	alerts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Alert, error) {
		var a Alert
		err := row.Scan(&a.ID, &a.HostID, &a.SubjectID, &a.Kind, &a.Severity, &a.Source, &a.FirstSeen, &a.LastSeen,
			&a.Observations, &a.AcknowledgedAt, &a.ResolvedAt, &a.Suppressed, &a.Pending, &a.Delivered, &a.Failed, &a.JobErrorCode)
		return a, err
	})
	if len(alerts) > page {
		return alerts[:page], alerts[page-1].ID, err
	}
	return nonNil(alerts), "", err
}

func (s *Service) Acknowledge(ctx context.Context, actor auth.User, id string) error {
	if !agent.ValidID(id) {
		return ErrMissing
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `UPDATE alerts SET acknowledged_at=clock_timestamp(),acknowledged_by=$3,
			resolved_at=CASE WHEN kind LIKE 'ha.failover.%' THEN COALESCE(resolved_at,clock_timestamp()) ELSE resolved_at END
			WHERE organization_id=$1 AND id=$2 AND acknowledged_at IS NULL`, actor.OrganizationID, id, actor.ID)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return checkExists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM alerts WHERE organization_id=$1 AND id=$2)`, actor.OrganizationID, id)
		}
		return audit(ctx, tx, actor, id, "notifications.acknowledge")
	})
}

type Maintenance struct {
	ID       string    `json:"id"`
	HostID   *string   `json:"hostId"`
	Reason   string    `json:"reason"`
	StartsAt time.Time `json:"startsAt"`
	EndsAt   time.Time `json:"endsAt"`
}

type MaintenanceInput struct {
	HostID   string     `json:"hostId"`
	Reason   string     `json:"reason"`
	StartsAt *time.Time `json:"startsAt"`
	Minutes  int        `json:"minutes"`
}

func (s *Service) ListMaintenance(ctx context.Context, org string) ([]Maintenance, error) {
	rows, err := s.db.Query(ctx, `SELECT id::text,host_id::text,reason,starts_at,ends_at FROM notification_maintenance
		WHERE organization_id=$1 AND cancelled_at IS NULL AND ends_at>now() ORDER BY starts_at,id LIMIT 200`, org)
	if err != nil {
		return nil, err
	}
	windows, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Maintenance, error) {
		var m Maintenance
		err := row.Scan(&m.ID, &m.HostID, &m.Reason, &m.StartsAt, &m.EndsAt)
		return m, err
	})
	return nonNil(windows), err
}

func (s *Service) AddMaintenance(ctx context.Context, actor auth.User, input MaintenanceInput) error {
	input.Reason = strings.TrimSpace(input.Reason)
	if !validLabel(input.Reason, 200) || input.Minutes < 1 || input.Minutes > 60*24*30 {
		return ErrInput
	}
	if input.StartsAt != nil && (input.StartsAt.Before(time.Now().Add(-time.Minute)) || input.StartsAt.After(time.Now().Add(365*24*time.Hour))) {
		return ErrInput
	}
	var host *string
	if input.HostID != "" {
		if !agent.ValidID(input.HostID) {
			return ErrMissing
		}
		host = &input.HostID
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if host != nil {
			var id string
			err := tx.QueryRow(ctx, `SELECT id::text FROM host_connections WHERE organization_id=$1 AND id=$2 FOR KEY SHARE`,
				actor.OrganizationID, *host).Scan(&id)
			if err != nil {
				return missing(err)
			}
		}
		var id string
		err := tx.QueryRow(ctx, `INSERT INTO notification_maintenance (organization_id,host_id,reason,starts_at,ends_at)
			VALUES ($1,$2,$3,coalesce($4::timestamptz,statement_timestamp()),coalesce($4::timestamptz,statement_timestamp())+make_interval(mins=>$5))
			RETURNING id::text`, actor.OrganizationID, host, input.Reason, input.StartsAt, input.Minutes).Scan(&id)
		if err != nil {
			return err
		}
		return audit(ctx, tx, actor, id, "notifications.maintenance.create")
	})
}

func (s *Service) CancelMaintenance(ctx context.Context, actor auth.User, id string) error {
	if !agent.ValidID(id) {
		return ErrMissing
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `UPDATE notification_maintenance SET cancelled_at=clock_timestamp()
			WHERE organization_id=$1 AND id=$2 AND cancelled_at IS NULL AND ends_at>now()`, actor.OrganizationID, id)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return checkExists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM notification_maintenance WHERE organization_id=$1 AND id=$2)`, actor.OrganizationID, id)
		}
		return audit(ctx, tx, actor, id, "notifications.maintenance.cancel")
	})
}

type Channel struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	CreatedAt time.Time `json:"createdAt"`
}

type ChannelInput struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	URL        string `json:"url,omitempty"`
	SigningKey string `json:"signingKey,omitempty"`
	Relay      string `json:"relay,omitempty"`
	TLS        string `json:"tls,omitempty"`
	Username   string `json:"username,omitempty"`
	Password   string `json:"password,omitempty"`
	From       string `json:"from,omitempty"`
	To         string `json:"to,omitempty"`
}

func (s *Service) ListChannels(ctx context.Context, org string) ([]Channel, error) {
	rows, err := s.db.Query(ctx, `SELECT id::text,name,kind,created_at FROM notification_channels
		WHERE organization_id=$1 AND disabled_at IS NULL ORDER BY lower(name),id`, org)
	if err != nil {
		return nil, err
	}
	channels, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Channel, error) {
		var c Channel
		err := row.Scan(&c.ID, &c.Name, &c.Kind, &c.CreatedAt)
		return c, err
	})
	return nonNil(channels), err
}

func (s *Service) AddChannel(ctx context.Context, actor auth.User, input ChannelInput) error {
	input.Name = strings.TrimSpace(input.Name)
	if !validLabel(input.Name, 100) || !s.transport.validChannel(input) {
		return ErrInput
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return err
	}
	defer clear(payload)
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&id); err != nil {
			return err
		}
		sealed, err := s.vault.Seal(vaultKey(actor.OrganizationID, id), payload)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO notification_channels (id,organization_id,kind,name,settings) VALUES ($1,$2,$3,$4,$5)`,
			id, actor.OrganizationID, input.Kind, input.Name, sealed)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.ConstraintName == "notification_channels_name" {
			return ErrNameUsed
		}
		if err != nil {
			return err
		}
		return audit(ctx, tx, actor, id, "notifications.channel.create")
	})
}

func (s *Service) DisableChannel(ctx context.Context, actor auth.User, id string) error {
	if !agent.ValidID(id) {
		return ErrMissing
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `UPDATE notification_channels SET disabled_at=clock_timestamp(),settings=''::bytea
			WHERE organization_id=$1 AND id=$2 AND disabled_at IS NULL`, actor.OrganizationID, id)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return checkExists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM notification_channels WHERE organization_id=$1 AND id=$2)`, actor.OrganizationID, id)
		}
		return audit(ctx, tx, actor, id, "notifications.channel.disable")
	})
}

func checkExists(ctx context.Context, tx pgx.Tx, query, org, id string) error {
	var exists bool
	err := tx.QueryRow(ctx, query, org, id).Scan(&exists)
	if err == nil && !exists {
		return ErrMissing
	}
	return err
}

func audit(ctx context.Context, tx pgx.Tx, actor auth.User, id, action string) error {
	_, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
		VALUES ($1,$2,$3,$4,'success')`, actor.OrganizationID, actor.ID, id, action)
	return err
}

func missing(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrMissing
	}
	return err
}

func nonNil[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

func validLabel(value string, maxRunes int) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= maxRunes && strings.IndexFunc(value, unicode.IsControl) < 0
}

func vaultKey(org, id string) string { return "notification-channel:" + org + ":" + id }

func noRedirect(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }

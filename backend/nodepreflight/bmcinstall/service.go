// Package bmcinstall coordinates the management server's recorded Redfish launches.
package bmcinstall

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/nodepreflight/redfish"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/backend/updatecenter"
	update "virtualization-platform/update-engine"
)

var (
	ErrInput    = errors.New("invalid or unapproved BMC installer launch")
	ErrConflict = errors.New("another launch is reserved for the physical system or request ID")
	ErrMissing  = errors.New("BMC installer launch not found")
	ErrState    = errors.New("this BMC installer launch is not awaiting a power check")
	ErrCheck    = errors.New("BMC power status could not be verified")
)

type Credentials struct {
	Username    string `json:"username"`
	Password    string `json:"password"`
	Certificate string `json:"certificate"`
}

func (c Credentials) Valid() bool {
	return strings.TrimSpace(c.Username) != "" && len(c.Username) <= 128 &&
		len(c.Password) > 0 && len(c.Password) <= 4096 && len(c.Certificate) > 0 && len(c.Certificate) <= 128<<10
}

func (c Credentials) certificateHash() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(c.Certificate)))
}

type Target struct {
	Origin string `json:"origin"`
	System string `json:"system"`
	UUID   string `json:"uuid"`
}

type Approval struct {
	ID string `json:"id"`
	Target
	Slot      string `json:"slot"`
	Manifest  string `json:"manifestId"`
	Confirmed bool   `json:"confirmed"`
	Credentials
}

type Launch struct {
	ID string `json:"id"`
	Target
	Slot                                 string     `json:"slot"`
	Manifest                             string     `json:"manifestId"`
	Version                              string     `json:"version"`
	Status                               string     `json:"status"`
	Reason                               string     `json:"reason,omitempty"`
	Power                                string     `json:"powerState,omitempty"`
	PowerRequest                         *time.Time `json:"powerRequestedAt,omitempty"`
	CreatedAt                            time.Time  `json:"createdAt"`
	UpdatedAt                            time.Time  `json:"updatedAt"`
	organization, actor, certificateHash string
}

type Service struct {
	db      *pgxpool.Pool
	vault   *secrets.Vault
	updates *updatecenter.Service
	source  mediaSource
}

func New(db *pgxpool.Pool, vault *secrets.Vault, updates *updatecenter.Service) *Service {
	return &Service{db: db, vault: vault, updates: updates, source: mediaSource{
		directory: os.Getenv("BBHYPER_BMC_INSTALLER_BUNDLE"),
		address:   os.Getenv("BBHYPER_BMC_INSTALLER_URL"),
		caFile:    os.Getenv("BBHYPER_BMC_INSTALLER_CA_FILE"),
	}}
}

const launchColumns = `id::text,origin,system_path,system_uuid::text,slot_path,manifest_id,version,
	status,reason,power_state,power_requested_at,created_at,updated_at,organization_id::text,actor_id::text,certificate_hash`

func (l *Launch) fields() []any {
	return []any{&l.ID, &l.Origin, &l.System, &l.UUID, &l.Slot, &l.Manifest, &l.Version,
		&l.Status, &l.Reason, &l.Power, &l.PowerRequest, &l.CreatedAt, &l.UpdatedAt, &l.organization, &l.actor, &l.certificateHash}
}

func (s *Service) List(ctx context.Context, organization string) ([]Launch, error) {
	rows, err := s.db.Query(ctx, `SELECT `+launchColumns+` FROM bmc_installer_launches WHERE organization_id=$1
		ORDER BY (status IN ('queued','running','needs_check')) DESC,created_at DESC,id LIMIT 30`, organization)
	if err != nil {
		return nil, err
	}
	launches, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Launch, error) {
		var launch Launch
		err := row.Scan(launch.fields()...)
		return launch, err
	})
	if launches == nil {
		launches = []Launch{}
	}
	return launches, err
}

func (s *Service) find(ctx context.Context, id, org string) (Launch, error) {
	if !agent.ValidID(id) {
		return Launch{}, ErrMissing
	}
	var launch Launch
	err := s.db.QueryRow(ctx, `SELECT `+launchColumns+` FROM bmc_installer_launches WHERE id=$1 AND organization_id=$2`,
		id, org).Scan(launch.fields()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Launch{}, ErrMissing
	}
	return launch, err
}

func (s *Service) Queue(ctx context.Context, actor auth.User, approval Approval) (Launch, error) {
	approval.Origin = strings.TrimSuffix(strings.TrimSpace(approval.Origin), "/")
	approval.System = strings.TrimSpace(approval.System)
	approval.UUID = strings.ToLower(strings.TrimSpace(approval.UUID))
	approval.Username = strings.TrimSpace(approval.Username)
	if !approval.Confirmed || !agent.ValidID(approval.ID) || !agent.ValidID(approval.UUID) ||
		!update.ValidID(approval.Manifest) || !approval.Credentials.Valid() ||
		len(approval.Origin) > 1024 || len(approval.System) > 256 || approval.Slot == "" || len(approval.Slot) > 512 {
		return Launch{}, ErrInput
	}
	if err := redfish.ValidateInstallerTarget(approval.System, approval.UUID, approval.Slot); err != nil {
		return Launch{}, ErrInput
	}
	certHash := approval.Credentials.certificateHash()
	if existing, err := s.find(ctx, approval.ID, actor.OrganizationID); !errors.Is(err, ErrMissing) {
		return reuseLaunch(existing, err, actor, approval, certHash)
	}
	if _, err := redfish.NewManagement(ctx, approval.Origin, approval.Username, approval.Password, []byte(approval.Certificate)); err != nil {
		return Launch{}, ErrInput
	}
	media, err := s.Media()
	if err != nil || media.ID != approval.Manifest {
		return Launch{}, ErrMedia
	}
	plain, err := json.Marshal(approval.Credentials)
	if err != nil {
		return Launch{}, err
	}
	defer clear(plain)
	sealed, err := s.vault.Seal("bmc-installer:"+approval.ID, plain)
	if err != nil {
		return Launch{}, err
	}
	var launch Launch
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO bmc_installer_launches
			(id,organization_id,actor_id,origin,system_path,system_uuid,slot_path,certificate_hash,manifest_id,version,credentials)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING `+launchColumns,
			approval.ID, actor.OrganizationID, actor.ID, approval.Origin, approval.System, approval.UUID, approval.Slot,
			certHash, approval.Manifest, media.Version, sealed).Scan(launch.fields()...)
		if err != nil {
			return err
		}
		return audit(ctx, tx, launch, actor.ID, "node.bmc.launch", "queued")
	})
	var conflict *pgconn.PgError
	if errors.As(err, &conflict) && conflict.Code == "23505" {
		existing, err := s.find(ctx, approval.ID, actor.OrganizationID)
		if errors.Is(err, ErrMissing) {
			return Launch{}, ErrConflict
		}
		return reuseLaunch(existing, err, actor, approval, certHash)
	}
	return launch, err
}

func reuseLaunch(existing Launch, err error, actor auth.User, approval Approval, certHash string) (Launch, error) {
	if err != nil {
		return Launch{}, err
	}
	if existing.Target != approval.Target || existing.actor != actor.ID || existing.Slot != approval.Slot ||
		existing.Manifest != approval.Manifest || existing.certificateHash != certHash {
		return Launch{}, ErrConflict
	}
	return existing, nil
}

func audit(ctx context.Context, tx pgx.Tx, launch Launch, actor, action, result string) error {
	_, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,action,subject_id,result)
		VALUES ($1,$2,$3,$4,$5)`, launch.organization, actor, action, launch.UUID, result)
	return err
}

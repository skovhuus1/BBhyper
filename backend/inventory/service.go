package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/providers"
	proxmoxpbs "virtualization-platform/backend/providers/proxmox-pbs"
	proxmoxpdm "virtualization-platform/backend/providers/proxmox-pdm"
	proxmoxve "virtualization-platform/backend/providers/proxmox-ve"
	"virtualization-platform/backend/secrets"
)

var (
	ErrInput    = errors.New("invalid connection input")
	ErrExists   = errors.New("the provider is already registered")
	ErrNotFound = errors.New("provider connection not found")
)

type RemoteError struct{ Cause error }

func (e *RemoteError) Error() string { return "provider discovery failed" }
func (e *RemoteError) Unwrap() error { return e.Cause }

type RegisterInput struct {
	Name        string         `json:"name"`
	Datacenter  string         `json:"datacenter"`
	Kind        providers.Kind `json:"kind"`
	Endpoint    string         `json:"endpoint"`
	TokenID     string         `json:"tokenId"`
	TokenSecret string         `json:"tokenSecret"`
	CA          string         `json:"ca"`
}

type Connection struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Datacenter   string         `json:"datacenter"`
	DatacenterID string         `json:"datacenterId"`
	Cluster      *string        `json:"cluster"`
	ClusterID    *string        `json:"clusterId"`
	Kind         providers.Kind `json:"kind"`
	Endpoint     string         `json:"endpoint"`
	Version      string         `json:"version"`
	Status       string         `json:"status"`
	LastContact  *time.Time     `json:"lastContact"`
}

type ObservedResource struct {
	ID         string    `json:"id"`
	ProviderID string    `json:"providerId"`
	ObservedAt time.Time `json:"observedAt"`
	Stale      bool      `json:"stale"`
	providers.Resource
}

type Inventory struct {
	Connections []Connection       `json:"connections"`
	Resources   []ObservedResource `json:"resources"`
}

type Service struct {
	db    *pgxpool.Pool
	vault *secrets.Vault
}

func New(db *pgxpool.Pool, vault *secrets.Vault) *Service {
	return &Service{db: db, vault: vault}
}

type credential struct {
	TokenID     string
	TokenSecret string
	CA          string
}

func (s *Service) Register(ctx context.Context, user auth.User, input RegisterInput) (string, error) {
	name, datacenter := strings.TrimSpace(input.Name), strings.TrimSpace(input.Datacenter)
	if name == "" || datacenter == "" || len(name) > 160 || len(datacenter) > 160 {
		return "", ErrInput
	}
	endpoint, err := providers.NormalizeEndpoint(input.Endpoint)
	if err != nil {
		return "", err
	}
	key := credential{TokenID: input.TokenID, TokenSecret: input.TokenSecret, CA: input.CA}
	var started time.Time
	if err := s.db.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&started); err != nil {
		return "", err
	}
	snapshot, err := discover(ctx, input.Kind, endpoint, key)
	if err != nil {
		return "", err
	}
	var id string
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var datacenterID string
		if err := tx.QueryRow(ctx, `INSERT INTO datacenters (organization_id,name)
			VALUES ($1,$2) ON CONFLICT (organization_id,name) DO UPDATE SET name=EXCLUDED.name
			RETURNING id::text`, user.OrganizationID, datacenter).Scan(&datacenterID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO provider_connections
			(organization_id,datacenter_id,provider_kind,name,endpoint,status,last_attempt)
			VALUES ($1,$2,$3,$4,$5,'unknown',$6) RETURNING id::text`,
			user.OrganizationID, datacenterID, input.Kind, name, endpoint, started).Scan(&id); err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == "23505" {
				return ErrExists
			}
			return err
		}
		encoded, err := json.Marshal(key)
		if err != nil {
			return err
		}
		defer clear(encoded)
		ciphertext, err := s.vault.Seal("provider:"+id, encoded)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO encrypted_credentials (provider_id,ciphertext) VALUES ($1,$2)", id, ciphertext); err != nil {
			return err
		}
		if err := saveSnapshot(ctx, tx, id, snapshot); err != nil {
			return err
		}
		return audit(ctx, tx, user, id, "inventory.register", "success")
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

func (s *Service) Refresh(ctx context.Context, user auth.User, id string) error {
	var kind providers.Kind
	var endpoint string
	var ciphertext []byte
	var started time.Time
	err := s.db.QueryRow(ctx, `SELECT p.provider_kind,p.endpoint,c.ciphertext,clock_timestamp()
		FROM provider_connections p JOIN encrypted_credentials c ON c.provider_id=p.id
		WHERE p.organization_id=$1 AND p.id::text=$2`, user.OrganizationID, id).
		Scan(&kind, &endpoint, &ciphertext, &started)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	encoded, err := s.vault.Open("provider:"+id, ciphertext)
	if err != nil {
		return err
	}
	defer clear(encoded)
	var key credential
	if err := json.Unmarshal(encoded, &key); err != nil {
		return err
	}
	snapshot, discoveryErr := discover(ctx, kind, endpoint, key)
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// In-flight reads may finish out of order. An older probe must not replace a newer snapshot.
		result, err := tx.Exec(ctx, `UPDATE provider_connections SET last_attempt=$1
			WHERE id=$2 AND organization_id=$3 AND last_attempt<$1`, started, id, user.OrganizationID)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		if discoveryErr != nil {
			if _, err := tx.Exec(ctx, "UPDATE provider_connections SET status='unreachable' WHERE id=$1", id); err != nil {
				return err
			}
			return audit(ctx, tx, user, id, "inventory.refresh", "failed")
		}
		if err := saveSnapshot(ctx, tx, id, snapshot); err != nil {
			return err
		}
		return audit(ctx, tx, user, id, "inventory.refresh", "success")
	})
	if err != nil {
		return err
	}
	return discoveryErr
}

func (s *Service) List(ctx context.Context, organizationID string) (Inventory, error) {
	snapshot := Inventory{Connections: []Connection{}, Resources: []ObservedResource{}}
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		connections, err := tx.Query(ctx, `SELECT p.id::text,p.name,d.name,d.id::text,c.name,c.id::text,p.provider_kind,
			p.endpoint,p.version,p.status,p.last_contact FROM provider_connections p
			JOIN datacenters d ON d.id=p.datacenter_id LEFT JOIN clusters c ON c.provider_id=p.id
			WHERE p.organization_id=$1 ORDER BY d.name,p.name,p.id`, organizationID)
		if err != nil {
			return err
		}
		snapshot.Connections, err = pgx.CollectRows(connections, func(row pgx.CollectableRow) (Connection, error) {
			var entry Connection
			err := row.Scan(&entry.ID, &entry.Name, &entry.Datacenter, &entry.DatacenterID, &entry.Cluster, &entry.ClusterID,
				&entry.Kind, &entry.Endpoint, &entry.Version, &entry.Status, &entry.LastContact)
			return entry, err
		})
		if err != nil {
			return err
		}
		resources, err := tx.Query(ctx, `SELECT r.id::text,r.provider_id::text,r.observed_at,p.status<>'reachable',r.observed_state
			FROM inventory_resources r JOIN provider_connections p ON p.id=r.provider_id
			WHERE p.organization_id=$1 AND r.present ORDER BY r.resource_kind,r.external_id,r.id`, organizationID)
		if err != nil {
			return err
		}
		snapshot.Resources, err = pgx.CollectRows(resources, func(row pgx.CollectableRow) (ObservedResource, error) {
			var entry ObservedResource
			if err := row.Scan(&entry.ID, &entry.ProviderID, &entry.ObservedAt, &entry.Stale, &entry.Resource); err != nil {
				return entry, err
			}
			if entry.Stale {
				entry.Status = "unknown"
			}
			return entry, nil
		})
		return err
	})
	return snapshot, err
}

func discover(ctx context.Context, kind providers.Kind, endpoint string, key credential) (providers.Snapshot, error) {
	client, err := providers.NewClient(providers.Configuration{Kind: kind, Endpoint: endpoint, TokenID: key.TokenID, TokenSecret: key.TokenSecret, CA: key.CA})
	if err != nil {
		return providers.Snapshot{}, err
	}
	defer client.Close()
	var adapter providers.Adapter
	switch kind {
	case providers.PVE:
		adapter = proxmoxve.New(client)
	case providers.PDM:
		adapter = proxmoxpdm.New(client)
	case providers.PBS:
		adapter = proxmoxpbs.New(client)
	}
	probe, cancel := context.WithTimeout(ctx, 16*time.Second)
	defer cancel()
	snapshot, err := adapter.Discover(probe)
	if err != nil {
		return providers.Snapshot{}, &RemoteError{Cause: err}
	}
	return snapshot, nil
}

func saveSnapshot(ctx context.Context, tx pgx.Tx, id string, snapshot providers.Snapshot) error {
	var observed time.Time
	if err := tx.QueryRow(ctx, `UPDATE provider_connections SET version=$1,status='reachable',last_contact=clock_timestamp()
		WHERE id=$2 RETURNING last_contact`, snapshot.Version, id).Scan(&observed); err != nil {
		return err
	}
	if snapshot.ClusterName != nil {
		if _, err := tx.Exec(ctx, `INSERT INTO clusters (provider_id,name) VALUES ($1,$2)
			ON CONFLICT (provider_id) DO UPDATE SET name=EXCLUDED.name`, id, *snapshot.ClusterName); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, "UPDATE inventory_resources SET present=false WHERE provider_id=$1 AND present", id); err != nil {
		return err
	}
	batch := &pgx.Batch{}
	for _, resource := range snapshot.Resources {
		batch.Queue(`INSERT INTO inventory_resources (provider_id,resource_kind,external_id,observed_state,observed_at)
			VALUES ($1,$2,$3,$4,$5) ON CONFLICT (provider_id,resource_kind,external_id) DO UPDATE SET
			observed_state=EXCLUDED.observed_state,observed_at=EXCLUDED.observed_at,present=true`,
			id, resource.Kind, resource.ExternalID, resource, observed)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("persist observations: %w", err)
	}
	return nil
}

func audit(ctx context.Context, tx pgx.Tx, user auth.User, id, action, result string) error {
	_, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
		VALUES ($1,$2,$3,$4,$5)`, user.OrganizationID, user.ID, id, action, result)
	return err
}

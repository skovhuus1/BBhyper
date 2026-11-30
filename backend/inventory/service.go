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
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/secrets"
)

var (
	ErrInput    = errors.New("invalid host registration")
	ErrExists   = errors.New("this BBhyper agent is already registered")
	ErrNotFound = errors.New("BBhyper host not found")
	ErrIdentity = errors.New("the host agent reported a different identity")
)

type RemoteError struct{ Cause error }

func (e *RemoteError) Error() string { return "could not read BBhyper host inventory" }
func (e *RemoteError) Unwrap() error { return e.Cause }

type RegisterInput struct {
	Name       string `json:"name"`
	Datacenter string `json:"datacenter"`
	Cluster    string `json:"cluster"`
	Endpoint   string `json:"endpoint"`
	Token      string `json:"token"`
	TLS        string `json:"tlsCertificate"`
}

type Host struct {
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	Datacenter   string             `json:"datacenter"`
	DatacenterID string             `json:"datacenterId"`
	Cluster      *string            `json:"cluster"`
	ClusterID    *string            `json:"clusterId"`
	Endpoint     string             `json:"endpoint"`
	Version      string             `json:"version"`
	Hostname     string             `json:"hostname"`
	Kernel       string             `json:"kernel"`
	Capabilities agent.Capabilities `json:"capabilities"`
	Status       string             `json:"status"`
	LastContact  time.Time          `json:"lastContact"`
}

type ObservedResource struct {
	ID         string    `json:"id"`
	HostID     string    `json:"hostId"`
	ObservedAt time.Time `json:"observedAt"`
	Stale      bool      `json:"stale"`
	agent.Resource
}

type Inventory struct {
	Hosts     []Host             `json:"hosts"`
	Resources []ObservedResource `json:"resources"`
}

type Service struct {
	db    *pgxpool.Pool
	vault *secrets.Vault
}

func New(db *pgxpool.Pool, vault *secrets.Vault) *Service {
	return &Service{db: db, vault: vault}
}

type credential struct {
	Token string `json:"token"`
	TLS   string `json:"tlsCertificate"`
}

func (s *Service) Register(ctx context.Context, user auth.User, input RegisterInput) (string, error) {
	name, datacenter, cluster := strings.TrimSpace(input.Name), strings.TrimSpace(input.Datacenter), strings.TrimSpace(input.Cluster)
	if name == "" || datacenter == "" || len(name) > 160 || len(datacenter) > 160 || len(cluster) > 160 {
		return "", ErrInput
	}
	endpoint, err := agent.NormalizeEndpoint(input.Endpoint)
	if err != nil {
		return "", err
	}
	key := credential{Token: strings.TrimSpace(input.Token), TLS: strings.TrimSpace(input.TLS)}
	snapshot, err := discover(ctx, endpoint, key)
	if err != nil {
		return "", err
	}
	var id string
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var datacenterID string
		if err := tx.QueryRow(ctx, `INSERT INTO datacenters (organization_id,name) VALUES ($1,$2)
			ON CONFLICT (organization_id,name) DO UPDATE SET name=EXCLUDED.name RETURNING id::text`, user.OrganizationID, datacenter).Scan(&datacenterID); err != nil {
			return err
		}
		var clusterID *string
		if cluster != "" {
			var value string
			if err := tx.QueryRow(ctx, `INSERT INTO host_clusters (organization_id,datacenter_id,name) VALUES ($1,$2,$3)
				ON CONFLICT (datacenter_id,name) DO UPDATE SET name=EXCLUDED.name RETURNING id::text`, user.OrganizationID, datacenterID, cluster).Scan(&value); err != nil {
				return err
			}
			clusterID = &value
		}
		var observed time.Time
		if err := tx.QueryRow(ctx, `INSERT INTO host_connections (organization_id,datacenter_id,cluster_id,agent_id,name,endpoint,
			hostname,version,kernel,capabilities,status,last_attempt,last_contact)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'reachable',statement_timestamp(),statement_timestamp())
			RETURNING id::text,last_contact`, user.OrganizationID, datacenterID, clusterID, snapshot.AgentID, name, endpoint,
			snapshot.Hostname, snapshot.Version, snapshot.Kernel, snapshot.Capabilities).Scan(&id, &observed); err != nil {
			var constraint *pgconn.PgError
			if errors.As(err, &constraint) && constraint.Code == "23505" {
				return ErrExists
			}
			return err
		}
		encoded, err := json.Marshal(key)
		if err != nil {
			return err
		}
		defer clear(encoded)
		ciphertext, err := s.vault.Seal("host:"+id, encoded)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO host_credentials (host_id,ciphertext) VALUES ($1,$2)", id, ciphertext); err != nil {
			return err
		}
		if err := saveResources(ctx, tx, id, observed, snapshot); err != nil {
			return err
		}
		return audit(ctx, tx, user, id, "host.register", "success")
	})
	return id, err
}

func (s *Service) List(ctx context.Context, organizationID string) (Inventory, error) {
	result := Inventory{Hosts: []Host{}, Resources: []ObservedResource{}}
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		hosts, err := tx.Query(ctx, `SELECT h.id::text,h.name,d.name,d.id::text,c.name,c.id::text,h.endpoint,h.version,
			h.hostname,h.kernel,h.capabilities,h.status,h.last_contact FROM host_connections h JOIN datacenters d ON d.id=h.datacenter_id
			LEFT JOIN host_clusters c ON c.id=h.cluster_id WHERE h.organization_id=$1 ORDER BY d.name,c.name,h.name,h.id`, organizationID)
		if err != nil {
			return err
		}
		result.Hosts, err = pgx.CollectRows(hosts, func(row pgx.CollectableRow) (Host, error) {
			var host Host
			err := row.Scan(&host.ID, &host.Name, &host.Datacenter, &host.DatacenterID, &host.Cluster, &host.ClusterID, &host.Endpoint,
				&host.Version, &host.Hostname, &host.Kernel, &host.Capabilities, &host.Status, &host.LastContact)
			return host, err
		})
		if err != nil {
			return err
		}
		resources, err := tx.Query(ctx, `SELECT r.id::text,r.host_id::text,r.observed_at,
			(h.status<>'reachable' OR NOT r.observation_valid),r.observed_state
			FROM host_resources r JOIN host_connections h ON h.id=r.host_id
			WHERE h.organization_id=$1 AND r.present ORDER BY r.kind,r.external_id,r.id`, organizationID)
		if err != nil {
			return err
		}
		result.Resources, err = pgx.CollectRows(resources, func(row pgx.CollectableRow) (ObservedResource, error) {
			var entry ObservedResource
			if err := row.Scan(&entry.ID, &entry.HostID, &entry.ObservedAt, &entry.Stale, &entry.Resource); err != nil {
				return entry, err
			}
			if entry.Stale {
				entry.Status = "unknown"
			}
			return entry, nil
		})
		return err
	})
	return result, err
}

func discover(ctx context.Context, endpoint string, key credential) (agent.Snapshot, error) {
	client, err := agent.NewClient(endpoint, key.Token, key.TLS)
	if err != nil {
		return agent.Snapshot{}, err
	}
	defer client.Close()
	snapshot, err := client.Inventory(ctx)
	if err != nil {
		return agent.Snapshot{}, &RemoteError{Cause: err}
	}
	return snapshot, nil
}

func saveResources(ctx context.Context, tx pgx.Tx, id string, observed time.Time, snapshot agent.Snapshot) error {
	for kind, available := range map[string]bool{
		"host": true, "vm": snapshot.Capabilities.QEMU.Available, "container": snapshot.Capabilities.LXC.Available,
		"storage": snapshot.Capabilities.Storage.Available,
	} {
		// Only a successful complete inventory can establish that a resource is gone.
		if _, err := tx.Exec(ctx, `UPDATE host_resources SET present=NOT $3,observation_valid=false
			WHERE host_id=$1 AND kind=$2 AND present`, id, kind, available); err != nil {
			return err
		}
	}
	batch := &pgx.Batch{}
	for _, record := range snapshot.Resources {
		batch.Queue(`INSERT INTO host_resources (host_id,kind,external_id,observed_state,observed_at)
			VALUES ($1,$2,$3,$4,$5) ON CONFLICT (host_id,kind,external_id) DO UPDATE SET
			observed_state=EXCLUDED.observed_state,observed_at=EXCLUDED.observed_at,present=true,observation_valid=true`,
			id, record.Kind, record.ExternalID, record, observed)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("persist host observations: %w", err)
	}
	return nil
}

func audit(ctx context.Context, tx pgx.Tx, user auth.User, id, action, result string) error {
	_, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
		VALUES ($1,$2,$3,$4,$5)`, user.OrganizationID, user.ID, id, action, result)
	return err
}

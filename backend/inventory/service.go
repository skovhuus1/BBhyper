package inventory

import (
	"context"
	"crypto/tls"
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
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/network-engine"
)

var (
	ErrInput      = errors.New("invalid host registration")
	ErrExists     = errors.New("this BBhyper agent is already registered")
	ErrNotFound   = errors.New("BBhyper host not found")
	ErrIdentity   = errors.New("the host agent reported a different identity")
	ErrLocalAgent = errors.New("the local BBHyper agent is not ready")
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
	NetworkMAC    string `json:"networkMac,omitempty"`
	NetworkSwitch string `json:"networkSwitch,omitempty"`
	CreatedBy     string `json:"createdBy,omitempty"`
}

type Inventory struct {
	Hosts     []Host             `json:"hosts"`
	Resources []ObservedResource `json:"resources"`
}

type Service struct {
	db              *pgxpool.Pool
	vault           *secrets.Vault
	identity        *tls.Certificate
	metricRetention time.Duration
}

func New(db *pgxpool.Pool, vault *secrets.Vault, identity *tls.Certificate, metricRetention time.Duration) *Service {
	return &Service{db: db, vault: vault, identity: identity, metricRetention: metricRetention}
}

type credential struct {
	Token string `json:"token"`
	TLS   string `json:"tlsCertificate"`
}

type enrollment struct {
	name, datacenter, cluster, endpoint string
	key                                 credential
	snapshot                            agent.Snapshot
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
	snapshot, err := s.discover(ctx, endpoint, key)
	if err != nil {
		return "", err
	}
	var id string
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		id, err = s.insertHost(ctx, tx, user, enrollment{
			name: name, datacenter: datacenter, cluster: cluster, endpoint: endpoint, key: key, snapshot: snapshot,
		})
		return err
	})
	return id, err
}

func (s *Service) RegisterLocal(ctx context.Context, tx pgx.Tx, user auth.User, token, certificate string) error {
	const endpoint = "https://127.0.0.1:9450"
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	key := credential{Token: token, TLS: certificate}
	snapshot, err := s.discover(probe, endpoint, key)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrLocalAgent, err)
	}
	_, err = s.insertHost(ctx, tx, user, enrollment{
		name: snapshot.Hostname, datacenter: "Lokal", endpoint: endpoint, key: key, snapshot: snapshot,
	})
	return err
}

func (s *Service) insertHost(ctx context.Context, tx pgx.Tx, user auth.User, entry enrollment) (string, error) {
	var datacenterID string
	if err := tx.QueryRow(ctx, `INSERT INTO datacenters (organization_id,name) VALUES ($1,$2)
		ON CONFLICT (organization_id,name) DO UPDATE SET name=EXCLUDED.name RETURNING id::text`, user.OrganizationID, entry.datacenter).Scan(&datacenterID); err != nil {
		return "", err
	}
	var clusterID *string
	if entry.cluster != "" {
		var value string
		if err := tx.QueryRow(ctx, `INSERT INTO host_clusters (organization_id,datacenter_id,name) VALUES ($1,$2,$3)
			ON CONFLICT (datacenter_id,name) DO UPDATE SET name=EXCLUDED.name RETURNING id::text`, user.OrganizationID, datacenterID, entry.cluster).Scan(&value); err != nil {
			return "", err
		}
		clusterID = &value
	}
	var id string
	var observed time.Time
	snapshot := entry.snapshot
	if err := tx.QueryRow(ctx, `INSERT INTO host_connections (organization_id,datacenter_id,cluster_id,agent_id,name,endpoint,
		hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'reachable',statement_timestamp(),statement_timestamp())
		RETURNING id::text,last_contact`, user.OrganizationID, datacenterID, clusterID, snapshot.AgentID, entry.name, entry.endpoint,
		snapshot.Hostname, snapshot.Version, snapshot.Kernel, snapshot.Capabilities).Scan(&id, &observed); err != nil {
		var constraint *pgconn.PgError
		if errors.As(err, &constraint) && constraint.Code == "23505" {
			return "", ErrExists
		}
		return "", err
	}
	encoded, err := json.Marshal(entry.key)
	if err != nil {
		return "", err
	}
	defer clear(encoded)
	ciphertext, err := s.vault.Seal("host:"+id, encoded)
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, "INSERT INTO host_credentials (host_id,ciphertext) VALUES ($1,$2)", id, ciphertext); err != nil {
		return "", err
	}
	if err := saveResources(ctx, tx, id, observed, snapshot); err != nil {
		return "", err
	}
	return id, audit(ctx, tx, user, id, "host.register", "success")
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
			(h.status<>'reachable' OR NOT r.observation_valid),r.observed_state,COALESCE(creator.username,'')
			FROM host_resources r JOIN host_connections h ON h.id=r.host_id
			LEFT JOIN jobs creation ON creation.id=CASE WHEN r.kind='vm' AND pg_input_is_valid(r.external_id,'uuid')
				THEN r.external_id::uuid END AND creation.organization_id=h.organization_id
				AND creation.status='completed' AND creation.kind IN ('vm.create','vm.create-with-media','vm.import','backup.restore')
			LEFT JOIN users creator ON creator.id=creation.actor_id AND creator.organization_id=h.organization_id
			WHERE h.organization_id=$1 AND r.present ORDER BY r.kind,r.external_id,r.id`, organizationID)
		if err != nil {
			return err
		}
		result.Resources, err = pgx.CollectRows(resources, func(row pgx.CollectableRow) (ObservedResource, error) {
			var entry ObservedResource
			if err := row.Scan(&entry.ID, &entry.HostID, &entry.ObservedAt, &entry.Stale, &entry.Resource, &entry.CreatedBy); err != nil {
				return entry, err
			}
			if entry.Stale {
				entry.Status = "unknown"
			}
			if entry.Kind == "vm" && entry.NetworkVLAN != 0 {
				entry.NetworkMAC = network.MAC(entry.ExternalID)
				entry.NetworkSwitch = network.Switch
			}
			return entry, nil
		})
		return err
	})
	return result, err
}

func (s *Service) discover(ctx context.Context, endpoint string, key credential) (agent.Snapshot, error) {
	return s.discoverSince(ctx, endpoint, key, cluster.HAEventCursor{})
}

func (s *Service) discoverSince(ctx context.Context, endpoint string, key credential, cursor cluster.HAEventCursor) (agent.Snapshot, error) {
	client, err := agent.NewClient(endpoint, key.Token, key.TLS, s.identity)
	if err != nil {
		return agent.Snapshot{}, err
	}
	defer client.Close()
	snapshot, err := client.InventorySince(ctx, cursor)
	if err != nil {
		return agent.Snapshot{}, &RemoteError{Cause: err}
	}
	return snapshot, nil
}

func saveResources(ctx context.Context, tx pgx.Tx, id string, observed time.Time, snapshot agent.Snapshot) error {
	if err := saveDisks(ctx, tx, id, observed, snapshot.Disks); err != nil {
		return fmt.Errorf("persist physical disk inventory: %w", err)
	}
	if snapshot.UpdateBoot != nil {
		if _, err := tx.Exec(ctx, `UPDATE host_connections SET boot_update=$2,boot_update_seen_at=$3 WHERE id=$1`,
			id, snapshot.UpdateBoot, observed); err != nil {
			return err
		}
		if err := jobs.ReconcileObservedBootUpdate(ctx, tx, id, *snapshot.UpdateBoot); err != nil {
			return err
		}
	}
	if receipt := snapshot.HostRestart; receipt != nil {
		if err := jobs.ReconcileObservedHostRestart(ctx, tx, id, *receipt); err != nil {
			return err
		}
	}
	if receipt := snapshot.UpdateInstall; receipt != nil {
		if _, err := tx.Exec(ctx, `INSERT INTO host_update_installations
			(host_id,plan_id,manifest_id,channel,previous_version,version,kernel,observed_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT (host_id,plan_id) DO NOTHING`,
			id, receipt.PlanID, receipt.ManifestID, receipt.Channel, receipt.PreviousVersion, receipt.Version, snapshot.Kernel, observed); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, "UPDATE host_connections SET quorum_observation=$2 WHERE id=$1", id, snapshot.QuorumState); err != nil {
		return err
	}
	for kind, available := range map[string]bool{
		"host": true, "vm": snapshot.Capabilities.QEMU.Available, "container": snapshot.Capabilities.LXC.Available,
		"storage": snapshot.Capabilities.Storage.Available && !snapshot.StorageInventoryIncomplete,
	} {
		// Only a successful complete inventory can establish that a resource is gone.
		if _, err := tx.Exec(ctx, `UPDATE host_resources SET present=NOT $3,observation_valid=false
			WHERE host_id=$1 AND kind=$2 AND present`, id, kind, available); err != nil {
			return err
		}
	}
	batch := &pgx.Batch{}
	for _, record := range snapshot.Resources {
		var counters any
		if record.Metrics != nil && record.Metrics.Valid() && (record.Kind != "storage" ||
			record.StorageFilesystem != "" && record.Status == "available" && record.Metrics.DatastoreIO != nil) {
			counters = record.Metrics
		}
		record.Metrics = nil
		batch.Queue(`WITH resource AS (
			INSERT INTO host_resources (host_id,kind,external_id,observed_state,observed_at)
			VALUES ($1,$2,$3,$4,$5) ON CONFLICT (host_id,kind,external_id) DO UPDATE SET
			observed_state=CASE WHEN host_resources.kind='storage' AND EXCLUDED.observed_state->>'status'='unavailable'
				AND EXCLUDED.observed_state ? 'storageFilesystem'
				AND EXCLUDED.observed_state->>'name'=host_resources.observed_state->>'name'
				AND NOT (EXCLUDED.observed_state ? 'storageVMStoreId') AND host_resources.observed_state ? 'storageVMStoreId'
				THEN EXCLUDED.observed_state || jsonb_build_object('storageVMStoreId',host_resources.observed_state->'storageVMStoreId')
				ELSE EXCLUDED.observed_state END,
			observed_at=EXCLUDED.observed_at,present=true,observation_valid=true
			RETURNING id
		)
		INSERT INTO resource_metric_samples (resource_id,bucket,observed_at,counters)
		SELECT id,date_bin(interval '30 seconds',$5,timestamptz '2000-01-01 UTC'),$5,$6::jsonb
		FROM resource WHERE $6::jsonb IS NOT NULL
		ON CONFLICT (resource_id,bucket) DO UPDATE SET observed_at=EXCLUDED.observed_at,counters=EXCLUDED.counters
		WHERE resource_metric_samples.observed_at<EXCLUDED.observed_at`,
			id, record.Kind, record.ExternalID, record, observed, counters)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("persist host observations: %w", err)
	}
	if page := snapshot.HAFailovers; page != nil {
		if err := recordHAFailoverPage(ctx, tx, id, snapshot.AgentID, *page); err != nil {
			return fmt.Errorf("record confirmed HA failovers: %w", err)
		}
	}
	if err := observeHardwareAlerts(ctx, tx, id, snapshot); err != nil {
		return fmt.Errorf("record hardware alerts: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT observe_inventory_alerts($1,$2)", id, observed); err != nil {
		return fmt.Errorf("record inventory alerts: %w", err)
	}
	return nil
}

func audit(ctx context.Context, tx pgx.Tx, user auth.User, id, action, result string) error {
	_, err := tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
		VALUES ($1,$2,$3,$4,$5)`, user.OrganizationID, user.ID, id, action, result)
	return err
}

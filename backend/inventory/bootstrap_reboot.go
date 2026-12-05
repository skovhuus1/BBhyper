package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/update-engine"
)

type BootstrapPending struct {
	Pending     bool       `json:"pending"`
	ManifestID  string     `json:"manifestId"`
	Endpoint    string     `json:"endpoint"`
	Version     string     `json:"version"`
	Name        string     `json:"name"`
	Datacenter  string     `json:"datacenter"`
	Cluster     string     `json:"cluster"`
	Kernel      string     `json:"kernel"`
	LastKernel  string     `json:"lastKernel,omitempty"`
	RequestedAt time.Time  `json:"requestedAt"`
	ScheduledAt *time.Time `json:"scheduledAt,omitempty"`
}

func (result BootstrapPending) Matches(manifest, name, datacenter, cluster string) bool {
	return result.ManifestID == manifest && result.Name == name && result.Datacenter == datacenter && result.Cluster == cluster
}

func (s *Service) BootstrapPending(ctx context.Context, organization, preflight string) (*BootstrapPending, error) {
	return readBootstrapPending(ctx, s.db, organization, preflight)
}

func readBootstrapPending(ctx context.Context, query bootstrapQuery, organization, preflight string) (*BootstrapPending, error) {
	result := BootstrapPending{Pending: true}
	err := query.QueryRow(ctx, `SELECT e.manifest_id,e.endpoint,e.version,e.name,e.datacenter,e.cluster,e.kernel,e.last_kernel,e.requested_at,e.scheduled_at
		FROM node_bootstrap_pending_enrollments e JOIN node_preflights p ON p.id=e.preflight_id
		WHERE p.organization_id=$1 AND p.id=$2`, organization, preflight).
		Scan(&result.ManifestID, &result.Endpoint, &result.Version, &result.Name, &result.Datacenter, &result.Cluster,
			&result.Kernel, &result.LastKernel, &result.RequestedAt, &result.ScheduledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *Service) PrepareBootstrapReboot(ctx context.Context, user auth.User, preflight string, receipt update.BootstrapAgentReceipt,
	name, datacenter, cluster string) error {
	if !agent.ValidID(preflight) || receipt.AgentID != preflight || !update.ValidID(receipt.ManifestID) || !update.ValidVersion(receipt.Version) ||
		!receipt.Reboot || !update.ValidBootstrapKernel(receipt.Kernel) || !agent.ValidToken(receipt.Token) || len(receipt.Certificate) == 0 ||
		name == "" || datacenter == "" || len(name) > 160 || len(datacenter) > 160 || len(cluster) > 160 {
		return ErrInput
	}
	endpoint, err := agent.NormalizeEndpoint(receipt.Endpoint)
	if err != nil {
		return err
	}
	key := credential{Token: receipt.Token, TLS: receipt.Certificate}
	encoded, err := json.Marshal(key)
	if err != nil {
		return err
	}
	defer clear(encoded)
	keyID := "node-bootstrap:" + preflight
	ciphertext, err := s.vault.Seal(keyID, encoded)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := lockBootstrapStage(ctx, tx, user, preflight, receipt.ManifestID, receipt.Version); err != nil {
			return err
		}
		existing, err := readBootstrapEnrollment(ctx, tx, user.OrganizationID, preflight)
		if err != nil {
			return err
		}
		if existing != nil {
			return ErrExists
		}
		pending, err := readBootstrapPending(ctx, tx, user.OrganizationID, preflight)
		if err != nil {
			return err
		}
		if pending != nil {
			if !pending.Matches(receipt.ManifestID, name, datacenter, cluster) || pending.Endpoint != endpoint ||
				pending.Version != receipt.Version || pending.Kernel != receipt.Kernel {
				return ErrBootstrapPlacement
			}
			var previous []byte
			if err := tx.QueryRow(ctx, "SELECT credentials FROM node_bootstrap_pending_enrollments WHERE preflight_id=$1",
				preflight).Scan(&previous); err != nil {
				return err
			}
			previousKey, err := s.bootstrapPendingCredential(preflight, previous)
			if err != nil {
				return err
			}
			if previousKey != key {
				return ErrIdentity
			}
			return nil
		}
		if _, err := tx.Exec(ctx, `INSERT INTO node_bootstrap_pending_enrollments (preflight_id,manifest_id,actor_id,version,
			endpoint,name,datacenter,cluster,kernel,credentials) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
			preflight, receipt.ManifestID, user.ID, receipt.Version, endpoint, name, datacenter, cluster, receipt.Kernel, ciphertext); err != nil {
			return err
		}
		return audit(ctx, tx, user, preflight, "node.bootstrap.reboot.prepare", receipt.Kernel)
	})
}

func (s *Service) MarkBootstrapRebootScheduled(ctx context.Context, organization, preflight string) error {
	_, err := s.db.Exec(ctx, `UPDATE node_bootstrap_pending_enrollments e SET scheduled_at=COALESCE(e.scheduled_at,now())
		FROM node_preflights p WHERE p.id=e.preflight_id AND p.organization_id=$1 AND p.id=$2`, organization, preflight)
	return err
}

type pendingBootstrapProbe struct {
	user        auth.User
	preflight   string
	manifest    string
	version     string
	kernel      string
	entry       enrollment
	credentials []byte
}

// PollBootstrapEnrollments completes a prepared enrollment using mutual TLS.
// The worker can resume after management restart and never needs SSH credentials.
func (s *Service) PollBootstrapEnrollments(ctx context.Context, log *slog.Logger) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.pollBootstrapEnrollments(ctx, log); err != nil && ctx.Err() == nil {
			log.Error("could not schedule pending node registrations", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) pollBootstrapEnrollments(ctx context.Context, log *slog.Logger) error {
	if _, err := s.db.Exec(ctx, `UPDATE managed_node_joins j SET grant_digest=NULL,delivery_digest=NULL,delivery_payload=NULL,registration_media=NULL
		WHERE j.grant_digest IS NOT NULL AND (j.expires_at<=now() OR EXISTS (
			SELECT 1 FROM bmc_installer_launches l WHERE l.id=j.launch_id AND l.status IN ('closed','failed')))`); err != nil {
		return err
	}
	rows, err := s.db.Query(ctx, `WITH targets AS (
			SELECT e.preflight_id,p.organization_id FROM node_bootstrap_pending_enrollments e
			JOIN node_preflights p ON p.id=e.preflight_id WHERE e.last_attempt<now()-interval '25 seconds'
			ORDER BY e.last_attempt,e.preflight_id LIMIT 8 FOR UPDATE OF e SKIP LOCKED
		)
		UPDATE node_bootstrap_pending_enrollments e SET last_attempt=clock_timestamp() FROM targets t WHERE e.preflight_id=t.preflight_id
		RETURNING t.organization_id::text,e.actor_id::text,e.preflight_id::text,e.manifest_id,e.version,e.kernel,
			e.endpoint,e.name,e.datacenter,e.cluster,e.credentials`)
	if err != nil {
		return err
	}
	probes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (pendingBootstrapProbe, error) {
		var probe pendingBootstrapProbe
		err := row.Scan(&probe.user.OrganizationID, &probe.user.ID, &probe.preflight, &probe.manifest, &probe.version, &probe.kernel,
			&probe.entry.endpoint, &probe.entry.name, &probe.entry.datacenter, &probe.entry.cluster, &probe.credentials)
		return probe, err
	})
	if err != nil {
		return err
	}
	var group sync.WaitGroup
	for _, pending := range probes {
		group.Go(func() {
			probe, stop := context.WithTimeout(ctx, 19*time.Second)
			defer stop()
			err := s.probeBootstrapEnrollment(probe, pending)
			var remote *RemoteError
			if err != nil && ctx.Err() == nil && !errors.As(err, &remote) {
				log.Warn("pending node registration could not be completed", "preflight", pending.preflight, "error", err.Error())
			}
		})
	}
	group.Wait()
	return nil
}

func (s *Service) probeBootstrapEnrollment(ctx context.Context, pending pendingBootstrapProbe) error {
	key, err := s.bootstrapPendingCredential(pending.preflight, pending.credentials)
	if err != nil {
		return err
	}
	snapshot, err := s.discover(ctx, pending.entry.endpoint, key)
	if err != nil {
		return err
	}
	if snapshot.AgentID != pending.preflight || snapshot.Version != pending.version {
		return ErrIdentity
	}
	if snapshot.Kernel != pending.kernel {
		_, err := s.db.Exec(ctx, "UPDATE node_bootstrap_pending_enrollments SET last_kernel=$2 WHERE preflight_id=$1",
			pending.preflight, snapshot.Kernel)
		return err
	}
	pending.entry.key, pending.entry.snapshot = key, snapshot
	_, err = s.registerObservedBootstrap(ctx, pending.user, pending.preflight, pending.manifest, pending.entry)
	return err
}

func (s *Service) bootstrapPendingCredential(preflight string, ciphertext []byte) (credential, error) {
	decoded, err := s.vault.Open("node-bootstrap:"+preflight, ciphertext)
	if err != nil {
		return credential{}, err
	}
	defer clear(decoded)
	var key credential
	err = json.Unmarshal(decoded, &key)
	return key, err
}

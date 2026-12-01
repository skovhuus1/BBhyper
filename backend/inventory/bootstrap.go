package inventory

import (
	"context"
	"encoding/pem"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/update-engine"
)

var ErrBootstrapController = errors.New("management TLS client identity is unavailable")
var ErrBootstrapPlacement = errors.New("the node is enrolled with another release or placement")
var ErrBootstrapKernel = errors.New("the enrolled agent did not report the approved kernel")

type BootstrapEnrollment struct {
	HostID     string    `json:"hostId"`
	ManifestID string    `json:"manifestId"`
	Name       string    `json:"name"`
	Datacenter string    `json:"datacenter"`
	Cluster    string    `json:"cluster"`
	Endpoint   string    `json:"endpoint"`
	Version    string    `json:"version"`
	EnrolledAt time.Time `json:"enrolledAt"`
}

func (s *Service) BootstrapController() ([]byte, error) {
	if s == nil || s.identity == nil || len(s.identity.Certificate) == 0 || s.identity.PrivateKey == nil {
		return nil, ErrBootstrapController
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.identity.Certificate[0]}), nil
}

type bootstrapQuery interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *Service) BootstrapEnrollment(ctx context.Context, organization, preflight string) (*BootstrapEnrollment, error) {
	return readBootstrapEnrollment(ctx, s.db, organization, preflight)
}

func readBootstrapEnrollment(ctx context.Context, query bootstrapQuery, organization, preflight string) (*BootstrapEnrollment, error) {
	var result BootstrapEnrollment
	err := query.QueryRow(ctx, `SELECT e.host_id::text,e.manifest_id,h.name,d.name,COALESCE(c.name,''),h.endpoint,h.version,e.enrolled_at
		FROM node_bootstrap_enrollments e JOIN host_connections h ON e.host_id=h.id
		JOIN datacenters d ON d.id=h.datacenter_id LEFT JOIN host_clusters c ON c.id=h.cluster_id
		WHERE h.organization_id=$1 AND e.preflight_id=$2`, organization, preflight).Scan(&result.HostID, &result.ManifestID,
		&result.Name, &result.Datacenter, &result.Cluster, &result.Endpoint, &result.Version, &result.EnrolledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (result BootstrapEnrollment) Matches(manifest, name, datacenter, cluster string) bool {
	return result.ManifestID == manifest && result.Name == name && result.Datacenter == datacenter && result.Cluster == cluster
}

func (s *Service) RegisterBootstrap(ctx context.Context, user auth.User, preflight string, receipt update.BootstrapAgentReceipt,
	name, datacenter, cluster string) (*BootstrapEnrollment, error) {
	if !agent.ValidID(preflight) || receipt.AgentID != preflight || !update.ValidID(receipt.ManifestID) || !update.ValidVersion(receipt.Version) ||
		name == "" || datacenter == "" || len(name) > 160 || len(datacenter) > 160 || len(cluster) > 160 {
		return nil, ErrInput
	}
	endpoint, err := agent.NormalizeEndpoint(receipt.Endpoint)
	if err != nil {
		return nil, err
	}
	key := credential{Token: receipt.Token, TLS: strings.TrimSpace(receipt.Certificate)}
	probe, stop := context.WithTimeout(ctx, 25*time.Second)
	defer stop()
	var snapshot agent.Snapshot
	for {
		snapshot, err = s.discover(probe, endpoint, key)
		if err == nil {
			break
		}
		var remote *RemoteError
		if !errors.As(err, &remote) {
			return nil, err
		}
		select {
		case <-probe.Done():
			return nil, err
		case <-time.After(time.Second):
		}
	}
	if snapshot.AgentID != preflight || snapshot.Version != receipt.Version {
		return nil, ErrIdentity
	}
	if receipt.Kernel != "" && receipt.Kernel != snapshot.Kernel {
		return nil, ErrBootstrapKernel
	}
	return s.registerObservedBootstrap(ctx, user, preflight, receipt.ManifestID, enrollment{
		name: name, datacenter: datacenter, cluster: cluster, endpoint: endpoint, key: key, snapshot: snapshot,
	})
}

func lockBootstrapStage(ctx context.Context, tx pgx.Tx, user auth.User, preflight, manifest, version string) error {
	var confirmed string
	if err := tx.QueryRow(ctx, `SELECT s.version FROM node_preflights p JOIN node_bootstrap_stages s ON s.preflight_id=p.id
		WHERE p.organization_id=$1 AND p.id=$2 AND s.manifest_id=$3 FOR UPDATE OF p`, user.OrganizationID, preflight, manifest).
		Scan(&confirmed); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if confirmed != version {
		return ErrIdentity
	}
	return nil
}

func (s *Service) registerObservedBootstrap(ctx context.Context, user auth.User, preflight, manifest string, entry enrollment) (*BootstrapEnrollment, error) {
	var result *BootstrapEnrollment
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := lockBootstrapStage(ctx, tx, user, preflight, manifest, entry.snapshot.Version); err != nil {
			return err
		}
		existing, err := readBootstrapEnrollment(ctx, tx, user.OrganizationID, preflight)
		if err != nil {
			return err
		}
		if existing != nil {
			if !existing.Matches(manifest, entry.name, entry.datacenter, entry.cluster) {
				return ErrBootstrapPlacement
			}
			result = existing
			return nil
		}
		pending, err := readBootstrapPending(ctx, tx, user.OrganizationID, preflight)
		if err != nil {
			return err
		}
		if pending != nil {
			if !pending.Matches(manifest, entry.name, entry.datacenter, entry.cluster) || pending.Endpoint != entry.endpoint {
				return ErrBootstrapPlacement
			}
			if pending.Kernel != entry.snapshot.Kernel {
				return ErrBootstrapKernel
			}
		}
		id, err := s.insertHost(ctx, tx, user, entry)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO node_bootstrap_enrollments (preflight_id,manifest_id,host_id) VALUES ($1,$2,$3)`,
			preflight, manifest, id); err != nil {
			return err
		}
		if pending != nil {
			if _, err := tx.Exec(ctx, "DELETE FROM node_bootstrap_pending_enrollments WHERE preflight_id=$1", preflight); err != nil {
				return err
			}
		}
		result, err = readBootstrapEnrollment(ctx, tx, user.OrganizationID, preflight)
		return err
	})
	return result, err
}

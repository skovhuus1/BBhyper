package inventory

import (
	"context"
	"errors"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
)

func (s *Service) LocalPairing(ctx context.Context, user auth.User, token, cert string, input agent.LocalPairingInput) (agent.LocalPairingState, error) {
	var empty agent.LocalPairingState
	const local = "https://127.0.0.1:9450"
	var host, id string
	err := s.db.QueryRow(ctx, "SELECT id::text,agent_id::text FROM host_connections WHERE organization_id=$1 AND endpoint=$2", user.OrganizationID, local).Scan(&host, &id)
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, ErrNotFound
	}
	if err != nil {
		return empty, err
	}
	client, err := agent.NewClient(local, token, cert, s.identity)
	if err != nil {
		return empty, err
	}
	defer client.Close()
	if input.Confirmed {
		// Record consent before dispatch. No codes or agent credentials enter the audit log.
		if err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error { return audit(ctx, tx, user, host, "node.join.accept", "approved") }); err != nil {
			return empty, err
		}
	}
	return client.LocalPairing(ctx, id, input)
}

type PairClusterInput struct {
	Host       string `json:"hostId"`
	Peer       string `json:"peerId"`
	Datacenter string `json:"datacenterId"`
	Name       string `json:"name"`
}

// PairCluster only groups two unassigned hosts. Never displace a member of an
// existing cluster, merge by matching a name, or rewrite ownership/quorum.
func (s *Service) PairCluster(ctx context.Context, user auth.User, input PairClusterInput) (string, error) {
	name := strings.TrimSpace(input.Name)
	if !agent.ValidID(input.Host) || !agent.ValidID(input.Peer) || input.Host == input.Peer || !agent.ValidID(input.Datacenter) || name == "" || len(name) > 160 || strings.ContainsFunc(name, unicode.IsControl) {
		return "", ErrInput
	}
	var cluster string
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var ok bool
		err := tx.QueryRow(ctx, `SELECT true FROM datacenters WHERE organization_id=$1 AND id=$2 FOR UPDATE`, user.OrganizationID, input.Datacenter).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrJoinPlacement
		}
		if err != nil {
			return err
		}
		var count int
		err = tx.QueryRow(ctx, `SELECT count(*) FROM (SELECT id FROM host_connections WHERE organization_id=$1 AND datacenter_id=$2 AND id IN ($3,$4)
       AND cluster_id IS NULL AND status='reachable' AND last_contact BETWEEN now()-interval '2 minutes' AND now()+interval '30 seconds'
       ORDER BY id FOR UPDATE) AS ready`, user.OrganizationID, input.Datacenter, input.Host, input.Peer).Scan(&count)
		if err != nil {
			return err
		}
		if count != 2 {
			return ErrJoinPlacement
		}
		err = tx.QueryRow(ctx, `INSERT INTO host_clusters(organization_id,datacenter_id,name) VALUES($1,$2,$3)
     ON CONFLICT(datacenter_id,name) DO NOTHING RETURNING id::text`, user.OrganizationID, input.Datacenter, name).Scan(&cluster)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrExists
		}
		if err != nil {
			return err
		}
		result, err := tx.Exec(ctx, `UPDATE host_connections SET cluster_id=$1 WHERE organization_id=$2 AND datacenter_id=$3 AND id IN ($4,$5) AND cluster_id IS NULL`, cluster, user.OrganizationID, input.Datacenter, input.Host, input.Peer)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 2 {
			return ErrJoinPlacement
		}
		for _, id := range []string{input.Host, input.Peer} {
			if err := audit(ctx, tx, user, id, "host.cluster.join", "completed"); err != nil {
				return err
			}
		}
		return audit(ctx, tx, user, cluster, "host.cluster.create", "completed")
	})
	return cluster, err
}

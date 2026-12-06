package inventory

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/cluster-engine"
)

func (s *Service) HostPlacement(ctx context.Context, organization, host string, change *cluster.HostPlacementChange) (cluster.HostPlacement, error) {
	var node string
	if err := s.db.QueryRow(ctx, `SELECT COALESCE(agent_id::text,'') FROM host_connections WHERE id=$1 AND organization_id=$2`,
		host, organization).Scan(&node); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return cluster.HostPlacement{}, ErrNotFound
		}
		return cluster.HostPlacement{}, err
	}
	return s.ChangeNodePlacement(ctx, node, change)
}

func (s *Service) ChangeNodePlacement(ctx context.Context, node string, change *cluster.HostPlacementChange) (cluster.HostPlacement, error) {
	config := s.liveMigrationQuorum
	if config == nil || !agent.ValidID(node) {
		return cluster.HostPlacement{}, cluster.ErrLiveMigrationAuthority
	}
	authority, closeQuorum, err := cluster.OpenLiveMigrationAuthority(ctx, config.scope, config.connection)
	if err != nil {
		return cluster.HostPlacement{}, err
	}
	defer closeQuorum()
	if change == nil {
		return authority.HostPlacement(ctx, node)
	}
	return authority.ChangeHostPlacement(ctx, node, *change)
}

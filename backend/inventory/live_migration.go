package inventory

import (
	"context"
	"maps"

	"virtualization-platform/backend/jobs"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

type liveMigrationQuorumConfig struct {
	scope      cluster.LiveMigrationQuorumScope
	connection cluster.OwnershipConnection
	network    map[string]compute.LiveMigrationNetworkEndpoint
}

// ConfigureLiveMigration is called at service startup before serving requests.
func (s *Service) ConfigureLiveMigration(scope cluster.LiveMigrationQuorumScope, quorum cluster.OwnershipConnection,
	endpoints map[string]compute.LiveMigrationNetworkEndpoint,
) jobs.LiveMigrationFlowProvider {
	migration := &liveMigrationQuorumConfig{scope: scope, connection: quorum, network: maps.Clone(endpoints)}
	s.liveMigrationQuorum = migration
	return func(ctx context.Context, organization, source, destination string, request jobs.LiveMigrationRequest) (jobs.LiveMigrationFlow, func(), error) {
		var empty jobs.LiveMigrationFlow
		move := request.Preparation.Handoff
		if !request.Valid() || move.Previous.VM.ClusterID != scope.ClusterID {
			return empty, nil, cluster.ErrOwnershipConflict
		}
		from, sourceID, err := s.connectAgent(ctx, s.db, organization, source)
		if err != nil {
			return empty, nil, err
		}
		to, destinationID, err := s.connectAgent(ctx, s.db, organization, destination)
		if err != nil {
			from.Close()
			return empty, nil, err
		}
		closeAgents := func() {
			from.Close()
			to.Close()
		}
		if sourceID != move.Previous.Owner.NodeID || destinationID != move.Destination.NodeID {
			closeAgents()
			return empty, nil, cluster.ErrOwnershipConflict
		}
		authority, closeQuorum, err := cluster.OpenLiveMigrationAuthority(ctx, scope, quorum)
		if err != nil {
			closeAgents()
			return empty, nil, err
		}
		return jobs.LiveMigrationFlow{Quorum: authority, Source: from, Destination: to}, func() {
			closeAgents()
			_ = closeQuorum()
		}, nil
	}
}

func (config *liveMigrationQuorumConfig) networkFor(move cluster.Handoff) compute.LiveMigrationNetwork {
	return compute.LiveMigrationNetwork{Source: config.network[move.Previous.Owner.NodeID], Destination: config.network[move.Destination.NodeID]}
}

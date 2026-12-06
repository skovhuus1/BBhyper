package agent

import (
	"context"
	"net/http"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

type migrationNetworkProbe interface {
	Offer() compute.LiveMigrationPeerOffer
	Wait(context.Context) error
}

type migrationNetworkConnection struct {
	Check compute.LiveMigrationNetworkCheck `json:"check"`
	Offer compute.LiveMigrationPeerOffer    `json:"offer"`
}

var migrationNetworkOffer = migrationStep[compute.LiveMigrationNetworkCheck, compute.LiveMigrationPeerOffer]{
	path: "network-offer", destination: true,
	identify: func(check compute.LiveMigrationNetworkCheck) (cluster.Handoff, bool) {
		return check.Preparation.Handoff, check.Valid()
	},
	confirm: func(check compute.LiveMigrationNetworkCheck, offer compute.LiveMigrationPeerOffer) bool {
		return check.ValidOffer(offer)
	},
}

var migrationNetworkConnect = migrationStep[migrationNetworkConnection, compute.LiveMigrationNetworkCheck]{
	path: "network-check",
	identify: func(input migrationNetworkConnection) (cluster.Handoff, bool) {
		return input.Check.Preparation.Handoff, input.Check.ValidOffer(input.Offer)
	},
	confirm: func(input migrationNetworkConnection, result compute.LiveMigrationNetworkCheck) bool {
		return result == input.Check
	},
}

func (peers *LiveMigrationPeerOperations) registerNetworkChecks(mux *http.ServeMux, agentID string, slots chan struct{}) {
	migrationNetworkOffer.register(mux, agentID, slots, 16<<10, peers.offerNetworkCheck)
	migrationNetworkConnect.register(mux, agentID, slots, 16<<10,
		func(ctx context.Context, input migrationNetworkConnection) (compute.LiveMigrationNetworkCheck, error) {
			return input.Check, migrationInspectionError(peers.checkProbe(ctx, input.Check, input.Offer))
		})
}

func (peers *LiveMigrationPeerOperations) offerNetworkCheck(ctx context.Context, check compute.LiveMigrationNetworkCheck) (compute.LiveMigrationPeerOffer, error) {
	select {
	case peers.probeSlots <- struct{}{}:
	default:
		return compute.LiveMigrationPeerOffer{}, VMError{"host_busy"}
	}
	probe, err := peers.listenProbe(ctx, check)
	if err != nil {
		<-peers.probeSlots
		return compute.LiveMigrationPeerOffer{}, migrationInspectionError(err)
	}
	go func() {
		defer func() { <-peers.probeSlots }()
		_ = probe.Wait(peers.ctx)
	}()
	return probe.Offer(), nil
}

func (c *Client) OfferLiveMigrationNetwork(ctx context.Context, agentID string, check compute.LiveMigrationNetworkCheck) (compute.LiveMigrationPeerOffer, error) {
	return migrationNetworkOffer.send(ctx, c, agentID, check)
}

func (c *Client) CheckLiveMigrationNetwork(ctx context.Context, agentID string, check compute.LiveMigrationNetworkCheck, offer compute.LiveMigrationPeerOffer) error {
	_, err := migrationNetworkConnect.send(ctx, c, agentID, migrationNetworkConnection{Check: check, Offer: offer})
	return err
}

const migrationNetworkEndpointsPath = "/v1/migration-network-endpoints/"

type migrationEndpointReport struct {
	AgentID   string                                 `json:"agentId"`
	Endpoints []compute.LiveMigrationNetworkEndpoint `json:"endpoints"`
}

func registerMigrationNetworkEndpoints(mux *http.ServeMux, agentID string, slots chan struct{},
	read func(context.Context) ([]compute.LiveMigrationNetworkEndpoint, error),
) {
	mux.HandleFunc("PUT "+migrationNetworkEndpointsPath+"{id}", operationHandler(agentID, slots, "invalid_migration_network",
		func(ctx context.Context, _ string, _ struct{}) (migrationEndpointReport, error) {
			endpoints, err := read(ctx)
			return migrationEndpointReport{AgentID: agentID, Endpoints: endpoints}, migrationInspectionError(err)
		},
		func(id string, _ struct{}) bool { return id == agentID }))
}

func (c *Client) LiveMigrationNetworkEndpoints(ctx context.Context, agentID string) ([]compute.LiveMigrationNetworkEndpoint, error) {
	if !ValidID(agentID) {
		return nil, ErrProtocol
	}
	var result migrationEndpointReport
	if err := c.jsonOperationLimit(ctx, agentID, migrationNetworkEndpointsPath+agentID, struct{}{}, &result, 1<<20); err != nil {
		return nil, err
	}
	if result.AgentID != agentID || result.Endpoints == nil {
		return nil, ErrProtocol
	}
	for _, endpoint := range result.Endpoints {
		if !endpoint.Valid() {
			return nil, ErrProtocol
		}
	}
	return result.Endpoints, nil
}

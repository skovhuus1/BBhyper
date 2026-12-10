package inventory

import (
	"context"

	"virtualization-platform/backend/agent"
)

func (s *Service) CopyReplicaPoint(ctx context.Context, organization, source, destination, id string,
	input agent.ReplicaPeerCopy,
) (agent.ReplicaPeerReceipt, error) {
	if source == destination || !agent.ValidID(organization) || !agent.ValidID(source) || !agent.ValidID(destination) ||
		!agent.ValidID(id) || !input.Valid() {
		return agent.ReplicaPeerReceipt{}, ErrInput
	}
	sourceClient, sourceAgent, err := s.connectAgent(ctx, s.db, organization, source)
	if err != nil {
		return agent.ReplicaPeerReceipt{}, err
	}
	defer sourceClient.Close()
	destinationClient, destinationAgent, err := s.connectAgent(ctx, s.db, organization, destination)
	if err != nil {
		return agent.ReplicaPeerReceipt{}, err
	}
	defer destinationClient.Close()
	return sourceClient.CopyReplicaPoint(ctx, sourceAgent, destinationClient, destinationAgent, id, input)
}

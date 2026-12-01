package inventory

import (
	"context"
	"errors"
	"net/http"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/network-engine"
)

func (s *Service) PlanVXLAN(ctx context.Context, organizationID, hostID, id string, change agent.VXLANChange) (network.VXLANPreview, error) {
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return network.VXLANPreview{}, err
	}
	defer client.Close()
	plan, err := client.PlanVXLAN(ctx, expectedID, id, change)
	if err != nil {
		return network.VXLANPreview{}, err
	}
	_, err = client.InspectVXLAN(ctx, expectedID, id, agent.VXLANStatusRequest{VLAN: change.VLAN})
	var response *agent.HTTPError
	if errors.As(err, &response) && response.Status == http.StatusNotFound {
		return network.VXLANPreview{}, agent.VMError{Code: "vxlan_monitoring_required"}
	}
	return plan, err
}

func (s *Service) ApplyVXLAN(ctx context.Context, organizationID, hostID, id string, plan network.VXLANPlan) error {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return err
	}
	defer client.Close()
	return client.ApplyVXLAN(ctx, expectedID, id, plan)
}

func (s *Service) InspectVXLAN(ctx context.Context, organizationID, hostID, id string, vlan uint16) (network.VXLANObservation, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return network.VXLANObservation{}, err
	}
	defer client.Close()
	return client.InspectVXLAN(ctx, expectedID, id, agent.VXLANStatusRequest{VLAN: vlan})
}

package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/compute-engine"
)

func (s *Service) CreateVM(ctx context.Context, organizationID, hostID, id string, request agent.VMRequest) (agent.VMResult, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return agent.VMResult{}, err
	}
	defer client.Close()
	result, err := client.CreateVM(ctx, expectedID, id, request)
	if err != nil {
		return agent.VMResult{}, err
	}
	s.refreshAfterOperation(ctx, organizationID, hostID)
	return result, nil
}

func (s *Service) FinishInstallation(ctx context.Context, organizationID, hostID, vmID string, input agent.FinishInstallationInput) (agent.VMResult, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return agent.VMResult{}, err
	}
	defer client.Close()
	result, err := client.FinishInstallation(ctx, expectedID, vmID, input)
	if err != nil {
		return agent.VMResult{}, err
	}
	s.refreshAfterOperation(ctx, organizationID, hostID)
	return result, nil
}

func (s *Service) PowerVM(ctx context.Context, organizationID, hostID, vmID string, input agent.PowerInput) (agent.VMResult, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return agent.VMResult{}, err
	}
	defer client.Close()
	if input.Action == compute.PowerStart {
		if err := s.preparePlannedVMRestart(ctx, client, expectedID, vmID, input); err != nil {
			return agent.VMResult{}, err
		}
	}
	result, err := client.PowerVM(ctx, expectedID, vmID, input)
	s.refreshAfterOperation(ctx, organizationID, hostID)
	return result, err
}

func (s *Service) EditVM(ctx context.Context, organizationID, hostID, vmID string, input agent.VMEditInput) (agent.VMEditResult, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return agent.VMEditResult{}, err
	}
	defer client.Close()
	result, err := client.EditVM(ctx, expectedID, vmID, input)
	s.refreshAfterOperation(ctx, organizationID, hostID)
	return result, err
}

func (s *Service) DeleteVM(ctx context.Context, organizationID, hostID, vmID string, input agent.VMDeleteInput) (agent.VMDeleteResult, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return agent.VMDeleteResult{}, err
	}
	defer client.Close()
	result, err := client.DeleteVM(ctx, expectedID, vmID, input)
	s.refreshAfterOperation(ctx, organizationID, hostID)
	return result, err
}

func (s *Service) ResizeVMDisk(ctx context.Context, organizationID, hostID, vmID string, input agent.DiskResizeInput) (agent.DiskResizeResult, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return agent.DiskResizeResult{}, err
	}
	defer client.Close()
	result, err := client.ResizeVMDisk(ctx, expectedID, vmID, input)
	s.refreshAfterOperation(ctx, organizationID, hostID)
	return result, err
}

func (s *Service) SetVMDiskLimits(ctx context.Context, organizationID, hostID, vmID string, input agent.DiskLimitsInput) (agent.DiskLimitsResult, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return agent.DiskLimitsResult{}, err
	}
	defer client.Close()
	result, err := client.SetVMDiskLimits(ctx, expectedID, vmID, input)
	s.refreshAfterOperation(ctx, organizationID, hostID)
	return result, err
}

func (s *Service) VerifyUbuntu(ctx context.Context, organizationID, hostID, id string) (agent.UbuntuResult, error) {
	client, expectedID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return agent.UbuntuResult{}, err
	}
	defer client.Close()
	result, err := client.VerifyUbuntu(ctx, expectedID, id)
	if err == nil && result.Phase == compute.UbuntuVerified {
		s.refreshAfterOperation(ctx, organizationID, hostID)
	}
	return result, err
}

type agentQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *Service) connectAgent(ctx context.Context, query agentQueryer, organizationID, hostID string) (*agent.Client, string, error) {
	var endpoint, expectedID string
	var ciphertext []byte
	err := query.QueryRow(ctx, `SELECT h.endpoint,h.agent_id::text,c.ciphertext
		FROM host_connections h JOIN host_credentials c ON c.host_id=h.id
		WHERE h.organization_id=$1 AND h.id=$2`, organizationID, hostID).Scan(&endpoint, &expectedID, &ciphertext)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", agent.VMError{Code: "host_not_found"}
	}
	if err != nil {
		return nil, "", err
	}
	key, err := s.hostCredential(hostID, ciphertext)
	if err != nil {
		return nil, "", err
	}
	client, err := agent.NewClient(endpoint, key.Token, key.TLS, s.identity)
	return client, expectedID, err
}

func (s *Service) refreshAfterOperation(ctx context.Context, organizationID, hostID string) {
	refresh, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Periodic inventory reconciles separately if the node cannot be read immediately.
	_ = s.refresh(refresh, organizationID, hostID, nil)
}

func (s *Service) hostCredential(id string, ciphertext []byte) (credential, error) {
	encoded, err := s.vault.Open("host:"+id, ciphertext)
	if err != nil {
		return credential{}, err
	}
	defer clear(encoded)
	var key credential
	err = json.Unmarshal(encoded, &key)
	return key, err
}

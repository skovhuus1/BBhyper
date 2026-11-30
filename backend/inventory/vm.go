package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
)

func (s *Service) CreateVM(ctx context.Context, organizationID, hostID, id string, request agent.VMRequest) (agent.VMResult, error) {
	var endpoint, expectedID string
	var ciphertext []byte
	err := s.db.QueryRow(ctx, `SELECT h.endpoint,h.agent_id::text,c.ciphertext
		FROM host_connections h JOIN host_credentials c ON c.host_id=h.id
		WHERE h.organization_id=$1 AND h.id=$2`, organizationID, hostID).Scan(&endpoint, &expectedID, &ciphertext)
	if errors.Is(err, pgx.ErrNoRows) {
		return agent.VMResult{}, agent.VMError{Code: "host_not_found"}
	}
	if err != nil {
		return agent.VMResult{}, err
	}
	key, err := s.hostCredential(hostID, ciphertext)
	if err != nil {
		return agent.VMResult{}, err
	}
	client, err := agent.NewClient(endpoint, key.Token, key.TLS, s.identity)
	if err != nil {
		return agent.VMResult{}, err
	}
	defer client.Close()
	result, err := client.CreateVM(ctx, expectedID, id, request)
	if err != nil {
		return agent.VMResult{}, err
	}
	refresh, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Periodic inventory reconciles separately if the node cannot be read immediately.
	_ = s.refresh(refresh, organizationID, hostID, nil)
	return result, nil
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

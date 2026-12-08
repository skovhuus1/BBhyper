package inventory

import (
	"context"
	"errors"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
)

func (s *Service) OpenHostConsole(ctx context.Context, organizationID, hostID string) (*websocket.Conn, error) {
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.OpenHostConsole(ctx, agentID)
}

func (s *Service) OpenConsole(ctx context.Context, organizationID, hostID, vmID string, kind agent.ConsoleKind) (*websocket.Conn, error) {
	if err := s.requireConsoleVM(ctx, organizationID, hostID, vmID); err != nil {
		return nil, err
	}
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.OpenConsole(ctx, agentID, vmID, kind)
}

func (s *Service) ConsolePreview(ctx context.Context, organizationID, hostID, vmID string) ([]byte, error) {
	if err := s.requireConsoleVM(ctx, organizationID, hostID, vmID); err != nil {
		return nil, err
	}
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.ConsolePreview(ctx, agentID, vmID)
}

func (s *Service) requireConsoleVM(ctx context.Context, organizationID, hostID, vmID string) error {
	var exists bool
	err := s.db.QueryRow(ctx, `SELECT true FROM host_resources r JOIN host_connections h ON h.id=r.host_id
		WHERE h.organization_id=$1 AND h.id=$2 AND r.kind='vm' AND r.external_id=$3 AND r.present`,
		organizationID, hostID, vmID).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return agent.VMError{Code: "vm_not_found"}
	}
	return err
}

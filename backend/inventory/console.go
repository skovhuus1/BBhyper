package inventory

import (
	"context"
	"errors"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
)

func (s *Service) OpenSerialConsole(ctx context.Context, organizationID, hostID, vmID string) (*websocket.Conn, error) {
	var exists bool
	err := s.db.QueryRow(ctx, `SELECT true FROM host_resources r JOIN host_connections h ON h.id=r.host_id
		WHERE h.organization_id=$1 AND h.id=$2 AND r.kind='vm' AND r.external_id=$3 AND r.present`,
		organizationID, hostID, vmID).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, agent.VMError{Code: "vm_not_found"}
	}
	if err != nil {
		return nil, err
	}
	client, agentID, err := s.connectAgent(ctx, s.db, organizationID, hostID)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.OpenSerialConsole(ctx, agentID, vmID)
}

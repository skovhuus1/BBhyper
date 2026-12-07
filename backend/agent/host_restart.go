package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"time"

	"virtualization-platform/update-engine"
)

const HostRestartTimeout = 50 * time.Second

type HostRestartControl func(context.Context, string, update.HostRestartCommand) (update.HostRestartReceipt, error)

func NewHostRestartControl(logger *slog.Logger) HostRestartControl {
	if os.Geteuid() != 0 || !update.BootNodeRebootSupported() {
		return nil
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return nil
	}
	return func(ctx context.Context, _ string, input update.HostRestartCommand) (update.HostRestartReceipt, error) {
		output, reason, err := runSystemBootCommand(ctx, "control-host-restart", input)
		if err != nil {
			logger.Warn("could not execute host restart control", "error", err.Error(), "reason", reason)
			return update.HostRestartReceipt{}, VMError{"host_restart_unconfirmed"}
		}
		var response update.HostRestartResponse
		if len(output) > 4096 || json.Unmarshal(output, &response) != nil {
			return update.HostRestartReceipt{}, ErrProtocol
		}
		if response.Receipt == nil {
			switch response.Code {
			case "host_restart_changed", "host_restart_pending", "host_restart_update_pending", "host_restart_workloads_active", "host_restart_backup_active",
				"host_restart_failed", "host_restart_ha_guard", "host_busy", "host_restart_unconfirmed":
				logger.Warn("node declined host restart control", "code", response.Code, "reason", reason)
				return update.HostRestartReceipt{}, VMError{response.Code}
			}
		}
		if response.Receipt == nil || response.Code != "" || !response.Receipt.Valid() || response.Receipt.HostRestartCommand != input {
			return update.HostRestartReceipt{}, ErrProtocol
		}
		return *response.Receipt, nil
	}
}

func hostRestartHandler(agentID string, control HostRestartControl) http.HandlerFunc {
	handler := timedOperationHandler(agentID, make(chan struct{}, 1), "invalid_host_restart", control,
		func(id string, input update.HostRestartCommand) bool { return id == input.OperationID && input.Valid() }, HostRestartTimeout)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"host_restart_mtls_required"})
			return
		}
		if len(r.Header.Values("X-BBHyper-Agent-ID")) != 1 {
			writeVM(w, http.StatusConflict, VMError{"host_identity"})
			return
		}
		handler(w, r)
	}
}

func (c *Client) ControlHostRestart(ctx context.Context, agentID string, input update.HostRestartCommand) (update.HostRestartReceipt, error) {
	var receipt update.HostRestartReceipt
	if !ValidID(agentID) || !input.Valid() {
		return receipt, ErrProtocol
	}
	request, err := c.operationRequest(ctx, agentID, "/v1/host-restarts/"+input.OperationID, input)
	if err != nil {
		return receipt, err
	}
	client := c.longClient(HostRestartTimeout)
	defer client.CloseIdleConnections()
	if err := requestJSON(client, request, &receipt, 4096); err != nil {
		return update.HostRestartReceipt{}, err
	}
	if !receipt.Valid() || receipt.HostRestartCommand != input {
		return update.HostRestartReceipt{}, ErrProtocol
	}
	return receipt, nil
}

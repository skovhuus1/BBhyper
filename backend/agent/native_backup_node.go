package agent

import (
	"context"
	"errors"
	"net/http"
	"os/exec"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/host-os"
)

func (l Linux) ConfigureNativeBackupNode(ctx context.Context, _ string, input backup.NativeBackupNodeCommand) (backup.NativeBackupNodeState, error) {
	systemctl := func(action string) error {
		return exec.CommandContext(ctx, "/usr/bin/systemctl", "--system", "--no-ask-password", action, backup.NativeBackupUnit).Run()
	}
	if input.Action == "enable" && hostos.InstallationRole() == hostos.RoleBackup && systemctl("is-active") != nil {
		if err := exec.CommandContext(ctx, "/usr/lib/bbhyper/bbhyper-init", "--backup-certificate").Run(); err != nil {
			return backup.NativeBackupNodeState{}, VMError{"backup_node_configuration_failed"}
		}
	}
	state, err := backup.ConfigureNativeBackupNode(input)
	if errors.Is(err, backup.ErrBusy) {
		return state, VMError{"backup_node_busy"}
	}
	if err != nil {
		return state, VMError{"backup_node_configuration_failed"}
	}
	var action string
	switch input.Action {
	case "enable":
		action = "start"
	case "disable":
		action = "stop"
	}
	if action != "" && systemctl(action) != nil {
		return state, VMError{"backup_node_service_failed"}
	}
	state.Serving = state.Enabled && systemctl("is-active") == nil
	if input.Action == "enable" && !state.Serving {
		return state, VMError{"backup_node_service_failed"}
	}
	return state, nil
}

func nativeBackupNodeHandler(agentID string, configure func(context.Context, string, backup.NativeBackupNodeCommand) (backup.NativeBackupNodeState, error)) http.HandlerFunc {
	handler := boundedOperationHandler(agentID, make(chan struct{}, 1), "invalid_backup_node_command", configure,
		func(id string, input backup.NativeBackupNodeCommand) bool { return id == agentID && input.Valid() },
		22*time.Second, 4096)
	protected := requireRepositorySetupController(handler, "backup_node_unavailable")
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		protected(w, r)
	}
}

func (c *Client) ConfigureNativeBackupNode(ctx context.Context, agentID string, input backup.NativeBackupNodeCommand) (backup.NativeBackupNodeState, error) {
	if !ValidID(agentID) || !input.Valid() {
		return backup.NativeBackupNodeState{}, ErrProtocol
	}
	var result backup.NativeBackupNodeState
	if err := c.jsonOperationLimit(ctx, agentID, "/v1/native-backup-node/"+agentID, input, &result, 96<<10); err != nil {
		return backup.NativeBackupNodeState{}, err
	}
	if (result.Token == "") != (result.TokenExportID == "") || (result.Token != "" && result.TokenExportID != input.ID) {
		return backup.NativeBackupNodeState{}, ErrProtocol
	}
	return result, nil
}

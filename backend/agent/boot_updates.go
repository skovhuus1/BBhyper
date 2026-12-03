package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"strings"

	"virtualization-platform/update-engine"
)

const defaultNodeUpdateTransactions = "/var/lib/bbhyper/update-transactions"

// EnableBootUpdates delegates the fixed boot-reservation command to systemd so
// the agent can keep its read-only system mount namespace.
func (r *UpdateReceiver) EnableBootUpdates(logger *slog.Logger) {
	if r.paths.SystemRoot != "/" || r.paths.Transactions != defaultNodeUpdateTransactions || os.Geteuid() != 0 {
		return
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return
	}
	r.bootReboot = update.BootNodeRebootSupported()
	r.bootControl = func(ctx context.Context, input update.BootNodeCommand) (update.BootNodeUpdate, error) {
		output, reason, err := runSystemBootCommand(ctx, "control-boot-update", input)
		if err != nil {
			logger.Warn("could not execute boot update control", "error", err.Error(), "reason", reason)
			return update.BootNodeUpdate{}, VMError{"update_boot_interrupted"}
		}
		var response update.BootNodeResponse
		if len(output) > 8192 || json.Unmarshal(output, &response) != nil {
			return update.BootNodeUpdate{}, ErrProtocol
		}
		if response.Update == nil {
			switch response.Code {
			case "update_boot_changed", "host_busy", "update_boot_interrupted", "update_boot_rejected", "update_boot_workloads_active":
				logger.Warn("node declined boot update control", "code", response.Code, "reason", reason)
				return update.BootNodeUpdate{}, VMError{response.Code}
			}
		}
		if response.Update == nil || response.Code != "" || !input.MatchesResult(*response.Update) {
			return update.BootNodeUpdate{}, ErrProtocol
		}
		return *response.Update, nil
	}
}

func runSystemBootCommand(ctx context.Context, command string, input any) ([]byte, string, error) {
	data, err := json.Marshal(input)
	if err != nil {
		return nil, "", err
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--wait", "--pipe", "--collect",
		"--no-ask-password", "--service-type=exec", "--property=PrivateNetwork=yes", "--property=RuntimeMaxSec=12min",
		"/usr/lib/bbhyper/bbhyper-release", command)
	cmd.Stdin = bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	return output, strings.TrimSpace(string(stderr.Bytes()[:min(1024, stderr.Len())])), err
}

func (r *UpdateReceiver) BootUpdatesAvailable() bool { return r != nil && r.bootControl != nil }
func (r *UpdateReceiver) BootRebootAvailable() bool  { return r.BootUpdatesAvailable() && r.bootReboot }

func nodeBootUpdateHandler(agentID string, receiver *UpdateReceiver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorizeNodeUpdate(w, r, agentID) {
			return
		}
		contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || contentType != "application/json" {
			writeVM(w, http.StatusBadRequest, VMError{"invalid_update_request"})
			return
		}
		body := http.MaxBytesReader(w, r.Body, 4096)
		defer body.Close()
		decoder := json.NewDecoder(body)
		decoder.DisallowUnknownFields()
		var input update.BootNodeCommand
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || !input.Valid() || input.PlanID != r.PathValue("id") {
			writeVM(w, http.StatusBadRequest, VMError{"invalid_update_request"})
			return
		}
		if input.Action == "schedule" && input.Channel != receiver.policy.Channel {
			writeVM(w, http.StatusConflict, VMError{"update_boot_rejected"})
			return
		}
		if input.Action == "reboot" && !receiver.BootRebootAvailable() {
			writeVM(w, http.StatusConflict, VMError{"update_boot_rejected"})
			return
		}
		select {
		case receiver.slot <- struct{}{}:
			defer func() { <-receiver.slot }()
		default:
			writeVM(w, http.StatusServiceUnavailable, VMError{"host_busy"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), UpdateDeliveryTimeout)
		defer cancel()
		deadline, _ := ctx.Deadline()
		if err := http.NewResponseController(w).SetWriteDeadline(deadline); err != nil {
			writeVM(w, http.StatusServiceUnavailable, VMError{"update_boot_interrupted"})
			return
		}
		result, err := receiver.bootControl(ctx, input)
		if err == nil {
			writeVM(w, http.StatusOK, result)
			return
		}
		var failure VMError
		if !errors.As(err, &failure) {
			failure = VMError{"update_boot_interrupted"}
		}
		switch failure.Code {
		case "update_boot_changed", "update_boot_rejected", "update_boot_workloads_active":
			writeVM(w, http.StatusConflict, failure)
		default:
			writeVM(w, http.StatusServiceUnavailable, failure)
		}
	}
}

func (c *Client) ControlBootUpdate(ctx context.Context, agentID string, input update.BootNodeCommand) (update.BootNodeUpdate, error) {
	if !ValidID(agentID) || !input.Valid() {
		return update.BootNodeUpdate{}, VMError{"invalid_update_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, UpdateDeliveryTimeout)
	defer cancel()
	request, err := c.operationRequest(ctx, agentID, "/v1/updates/"+input.PlanID+"/boot", input)
	if err != nil {
		return update.BootNodeUpdate{}, err
	}
	stream := c.updateHTTPClient()
	defer stream.CloseIdleConnections()
	response, err := stream.Do(request)
	if err != nil {
		return update.BootNodeUpdate{}, err
	}
	defer response.Body.Close()
	var result update.BootNodeUpdate
	if err := readUpdateResponse(response, &result); err != nil {
		return update.BootNodeUpdate{}, err
	}
	if !input.MatchesResult(result) {
		return update.BootNodeUpdate{}, ErrProtocol
	}
	return result, nil
}

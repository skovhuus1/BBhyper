package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/nodepreflight"
	"virtualization-platform/update-engine"
)

func (s *Server) enrollNodeBootstrap(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "nodes.enroll")
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !agent.ValidID(id) {
		writeError(w, http.StatusNotFound, "node_preflight_missing", "The node preflight was not found.")
		return
	}
	var body struct {
		ManifestID     string `json:"manifestId"`
		Name           string `json:"name"`
		Datacenter     string `json:"datacenter"`
		Cluster        string `json:"cluster"`
		Confirmed      bool   `json:"confirmed"`
		RebootApproved bool   `json:"rebootApproved,omitempty"`
		nodeSSHCredentials
	}
	if !decodeBody(w, r, &body, 64*1024) {
		return
	}
	name, datacenter, cluster := strings.TrimSpace(body.Name), strings.TrimSpace(body.Datacenter), strings.TrimSpace(body.Cluster)
	if !body.Confirmed || !update.ValidID(body.ManifestID) || name == "" || datacenter == "" ||
		len(name) > 160 || len(datacenter) > 160 || len(cluster) > 160 {
		writeError(w, http.StatusBadRequest, "node_enrollment_approval", "Select a staged release and confirm the node name and placement.")
		return
	}
	request := body.request()
	defer request.Clear()
	ctx, cancel := context.WithTimeout(r.Context(), nodepreflight.BootstrapTimeout)
	defer cancel()
	var approved nodepreflight.Report
	settings := nodepreflight.Activation{ID: id, ManifestID: body.ManifestID}
	err := s.db.QueryRow(ctx, `SELECT p.report,s.version,s.channel,
			COALESCE((SELECT d.kernel->>'installed' FROM node_dependency_installations d WHERE d.preflight_id=p.id
				ORDER BY d.installed_at DESC,d.manifest_id LIMIT 1),'')
		FROM node_preflights p
		JOIN node_bootstrap_stages s ON s.preflight_id=p.id
		WHERE p.organization_id=$1 AND p.id=$2 AND s.manifest_id=$3`, user.OrganizationID, id, body.ManifestID).
		Scan(&approved, &settings.Version, &settings.Channel, &settings.Reboot.Kernel)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "node_enrollment_stage", "The staged release was not found for this node inspection.")
		return
	}
	if err != nil {
		s.internalError(w, "read approved node enrollment", err)
		return
	}
	if s.inventory == nil {
		s.nodeEnrollmentError(w, inventory.ErrBootstrapController)
		return
	}
	existing, err := s.inventory.BootstrapEnrollment(ctx, user.OrganizationID, id)
	if err != nil {
		s.internalError(w, "read node enrollment", err)
		return
	}
	if existing != nil {
		if !existing.Matches(body.ManifestID, name, datacenter, cluster) {
			s.nodeEnrollmentError(w, inventory.ErrBootstrapPlacement)
			return
		}
		writeJSON(w, http.StatusOK, existing)
		return
	}
	pending, err := s.inventory.BootstrapPending(ctx, user.OrganizationID, id)
	if err != nil {
		s.internalError(w, "read pending node enrollment", err)
		return
	}
	if pending != nil {
		if !pending.Matches(body.ManifestID, name, datacenter, cluster) {
			s.nodeEnrollmentError(w, inventory.ErrBootstrapPlacement)
			return
		}
		settings.Reboot.Kernel = pending.Kernel
	}
	if settings.Reboot.Kernel == "" && body.RebootApproved {
		writeError(w, http.StatusBadRequest, "node_reboot_kernel_missing", "Install a signed Debian dependency profile with a kernel before approving a restart.")
		return
	}
	settings.Reboot.Approved = body.RebootApproved
	prepared := false
	settings.PersistReboot = func(ctx context.Context, receipt update.BootstrapAgentReceipt) error {
		err := s.inventory.PrepareBootstrapReboot(ctx, user, id, receipt, name, datacenter, cluster)
		prepared = err == nil
		return err
	}
	settings.Controller, err = s.inventory.BootstrapController()
	if err != nil {
		s.nodeEnrollmentError(w, err)
		return
	}
	settings.Verifier, settings.Keys, err = s.updates.BootstrapTrust()
	if err != nil {
		s.nodeEnrollmentError(w, err)
		return
	}
	deadline, _ := ctx.Deadline()
	if err := http.NewResponseController(w).SetWriteDeadline(deadline.Add(5 * time.Second)); err != nil {
		s.internalError(w, "set enrollment write deadline", err)
		return
	}
	receipt, err := s.nodeInspector.Activate(ctx, request, approved, settings)
	if err != nil {
		if prepared || errors.Is(err, inventory.ErrExists) {
			s.respondBootstrapProgress(w, r, user.OrganizationID, id)
			return
		}
		s.nodeEnrollmentError(w, err)
		return
	}
	request.Clear()
	if receipt.Reboot {
		if err := s.inventory.MarkBootstrapRebootScheduled(ctx, user.OrganizationID, id); err != nil {
			s.internalError(w, "record scheduled bootstrap reboot", err)
			return
		}
		s.respondBootstrapProgress(w, r, user.OrganizationID, id)
		return
	}
	result, err := s.inventory.RegisterBootstrap(ctx, user, id, receipt, name, datacenter, cluster)
	if err != nil {
		s.nodeEnrollmentError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) respondBootstrapProgress(w http.ResponseWriter, r *http.Request, organization, preflight string) {
	ctx := r.Context()
	pending, err := s.inventory.BootstrapPending(ctx, organization, preflight)
	if err != nil {
		s.internalError(w, "read prepared node enrollment", err)
		return
	}
	if pending != nil {
		writeJSON(w, http.StatusAccepted, pending)
		return
	}
	enrolled, err := s.inventory.BootstrapEnrollment(ctx, organization, preflight)
	if err != nil {
		s.internalError(w, "read completed node enrollment", err)
		return
	}
	if enrolled == nil {
		s.nodeEnrollmentError(w, inventory.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, enrolled)
}

func (s *Server) nodeEnrollmentError(w http.ResponseWriter, err error) {
	var remote *inventory.RemoteError
	switch {
	case errors.Is(err, inventory.ErrBootstrapController):
		writeError(w, http.StatusServiceUnavailable, "node_controller_unavailable", "Configure the management TLS client identity.")
	case errors.Is(err, inventory.ErrBootstrapPlacement), errors.Is(err, inventory.ErrExists):
		writeError(w, http.StatusConflict, "node_enrollment_placement", "This node already has an enrollment.")
	case errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "node_enrollment_stage", "The staged release was not found for this node inspection.")
	case errors.Is(err, nodepreflight.ErrActivationRejected):
		writeError(w, http.StatusBadGateway, "node_activation_rejected", "The node rejected activation. Check its installed dependencies and activation status before retrying.")
	case errors.Is(err, update.ErrBootstrapRebootApproval):
		writeError(w, http.StatusConflict, "node_reboot_approval_required", "Confirm the restart required to boot the installed kernel.")
	case errors.Is(err, update.ErrBootstrapBootloader):
		writeError(w, http.StatusConflict, "node_reboot_bootloader", "BBHyper could not confirm a safe one-time GRUB selection on this node.")
	case errors.Is(err, inventory.ErrBootstrapKernel):
		writeError(w, http.StatusConflict, "node_enrollment_kernel", "The agent did not report the approved kernel.")
	case errors.Is(err, nodepreflight.ErrBootstrapChanged):
		writeError(w, http.StatusConflict, "node_enrollment_changed", "The node inventory changed since preflight.")
	case errors.As(err, &remote), errors.Is(err, inventory.ErrIdentity), errors.Is(err, agent.ErrConfiguration):
		writeError(w, http.StatusBadGateway, "node_inventory_unavailable", "Management did not verify the node identity and inventory over mutual TLS.")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		writeError(w, http.StatusGatewayTimeout, "node_enrollment_interrupted", "Enrollment was interrupted. Retry with the same approval.")
	default:
		s.bootstrapStageError(w, err)
	}
}

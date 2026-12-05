package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"virtualization-platform/backend/nodepreflight/redfish"
)

func (s *Server) inspectNodeBMC(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, nodePreflightPermission)
	if !ok {
		return
	}
	var body struct {
		Origin      string `json:"origin"`
		System      string `json:"system"`
		UUID        string `json:"uuid"`
		Username    string `json:"username"`
		Password    string `json:"password"`
		Certificate string `json:"certificate"`
	}
	if !decodeBody(w, r, &body, 144*1024) {
		return
	}
	body.Origin = strings.TrimSpace(body.Origin)
	body.System = strings.TrimSpace(body.System)
	body.UUID = strings.TrimSpace(body.UUID)
	body.Username = strings.TrimSpace(body.Username)
	if body.Origin == "" || len(body.Origin) > 1024 || len(body.System) > 256 || len(body.UUID) != 36 ||
		body.Username == "" || len(body.Username) > 128 || len(body.Password) == 0 || len(body.Password) > 4096 ||
		len(body.Certificate) == 0 || len(body.Certificate) > 128*1024 {
		writeError(w, http.StatusBadRequest, "node_bmc_input", "Provide a valid BMC address, system identity, account and TLS certificate.")
		return
	}
	select {
	case s.bmcInspectSlots <- struct{}{}:
		defer func() { <-s.bmcInspectSlots }()
	default:
		writeError(w, http.StatusTooManyRequests, "node_bmc_busy", "Other BMC inspections are in progress.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	client, err := redfish.NewManagement(ctx, body.Origin, body.Username, body.Password, []byte(body.Certificate))
	body.Password = ""
	if errors.Is(err, redfish.ErrManagementTarget) {
		writeError(w, http.StatusBadRequest, "node_bmc_target", "The BMC management address is unavailable or disallowed.")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "node_bmc_input", "Provide a valid BMC address, account and TLS certificate.")
		return
	}
	defer client.CloseIdleConnections()
	report, err := client.Inspect(ctx, body.System, body.UUID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "node_bmc_unverified", "The BMC could not confirm the requested physical system and its media.")
		return
	}
	if _, err := s.db.Exec(r.Context(), `INSERT INTO audit_logs (organization_id,actor_id,action,subject_id,result)
		VALUES ($1,$2,'node.bmc.inspect',$3,'verified')`, actor.OrganizationID, actor.ID, report.UUID); err != nil {
		s.internalError(w, "record verified BMC inspection", err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

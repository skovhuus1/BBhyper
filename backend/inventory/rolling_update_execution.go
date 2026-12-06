package inventory

import (
	"context"
	"slices"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/jobs"
)

func (s *Service) InspectRollingUpdateHost(ctx context.Context, org string, plan jobs.RollingUpdatePlan,
	expected jobs.RollingUpdateHost, pauseID, reservationID string,
) (jobs.RollingHostInspection, error) {
	work, cancel := context.WithTimeout(ctx, 32*time.Second)
	defer cancel()
	report := RollingUpdatePreflight{ClusterID: plan.ClusterID, Channel: plan.Channel, ManifestID: plan.ManifestID}
	targets, err := s.rollingUpdateTargets(work, org, &report)
	if err != nil {
		return jobs.RollingHostInspection{}, err
	}
	reserve := s.rollingReserve(work, targets)
	allowed := make(map[string]bool, len(targets))
	members := make([]string, 0, len(targets))
	var target rollingUpdateTarget
	for _, peer := range targets {
		members = append(members, peer.id)
		if host, present := reserve.Hosts[peer.agentID]; present && !host.Placement.Paused {
			allowed[peer.id] = true
		}
		if peer.id == expected.ID {
			target = peer
		}
	}
	slices.Sort(members)
	if !slices.Equal(members, plan.Members) || target.agentID != expected.NodeID ||
		target.preparationID != expected.PreparationID || target.prepared == nil || target.prepared.PlanID != expected.PlanID {
		return jobs.RollingHostInspection{}, agent.VMError{Code: "rolling_update_plan_changed"}
	}
	target.pauseID, target.reservationID = pauseID, reservationID
	node := s.rollingUpdateNode(work, org, target, plan.Channel, plan.ManifestID, reserve, allowed)
	inspection := node.inspection
	inspection.Checks = node.Checks
	if slices.ContainsFunc(node.Checks, func(check RollingUpdateCheck) bool { return check.Code != "" }) {
		return inspection, nil
	}
	if node.AlreadyCurrent || node.Version != expected.Version || node.TargetVersion != expected.TargetVersion {
		return jobs.RollingHostInspection{}, agent.VMError{Code: "rolling_update_plan_changed"}
	}
	if pauseID != "" && len(inspection.Workloads) == 0 {
		// The boot job captures a baseline from the authenticated inventory. Its
		// revision guard rejects any change since the preceding live inspection.
		if err := s.refresh(work, org, expected.ID, nil); err != nil {
			return jobs.RollingHostInspection{}, err
		}
	}
	return inspection, nil
}

func (s *Service) ObserveRollingUpdateHealth(ctx context.Context, org string, target jobs.BootUpdateHealthTarget) jobs.RollingHealth {
	health := s.VerifyBootUpdateHealth(ctx, org, target)
	return jobs.RollingHealth{State: health.State, Checks: health.Checks}
}

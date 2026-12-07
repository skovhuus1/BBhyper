//go:build linux

package compute

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"virtualization-platform/cluster-engine"
)

const haFailoverLock = "/run/bbhyper-ha-failover"

type haFailoverWork struct {
	vm                 cluster.VM
	approvalID         string
	definitionRevision string
	reservation        cluster.Handoff
}

func EnableLocalHAFailover(ctx context.Context) error {
	node, err := localOwnershipNode()
	if err != nil {
		return err
	}
	presence, err := cluster.ObserveLocalHostPresence(ctx, node.NodeID)
	if err != nil {
		return err
	}
	if !presence.Present || presence.BootID != node.BootID {
		return cluster.ErrHADestinationUnconfirmed
	}
	return cluster.EnableHostHAFailover(ctx, node.NodeID)
}

// RunHAFailover runs one pass on an enrolled destination. Recovery requires
// a current policy that explicitly consents to automatic fencing.
func RunHAFailover(ctx context.Context) ([]FailoverActivationResult, error) {
	node, err := localOwnershipNode()
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(haFailoverLock, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	dir, err := os.Lstat(haFailoverLock)
	if err != nil {
		return nil, err
	}
	if !dir.IsDir() || dir.Mode().Perm() != 0700 {
		return nil, errors.New("invalid HA failover runtime directory")
	}
	var results []FailoverActivationResult
	err = WithDefinitionLock(ctx, haFailoverLock, true, func() error {
		var err error
		results, err = runLocalHAFailover(ctx, node)
		return err
	})
	return results, err
}

func runLocalHAFailover(ctx context.Context, node cluster.NodeBoot) ([]FailoverActivationResult, error) {
	snapshot, err := cluster.ObserveLocalHAOutages(ctx, node.NodeID)
	if err != nil {
		return nil, err
	}
	results, activationErr := resumeHAActivations(ctx, node, snapshot.PendingActivations, true)
	var failures []error
	if activationErr != nil {
		failures = append(failures, activationErr)
	}
	for _, work := range automaticHAWork(snapshot, node) {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		attempt, cancel := context.WithTimeout(ctx, 100*time.Second)
		result, err := applyAutomaticHA(attempt, node, work)
		cancel()
		switch {
		case errors.Is(err, cluster.ErrHAHandoffBlocked), errors.Is(err, cluster.ErrHAPlacementChanged),
			errors.Is(err, cluster.ErrOwnershipConflict), errors.Is(err, cluster.ErrHAReadinessUnconfirmed),
			errors.Is(err, cluster.ErrHADestinationUnconfirmed), errors.Is(err, cluster.ErrHAProtectionConflict):
			// A later pass obtains a fresh quorum snapshot after contention.
		case err != nil:
			failures = append(failures, fmt.Errorf("automatically recover HA VM %s: %w", work.vm.ID, err))
		case result != nil:
			results = append(results, *result)
		}
	}
	return results, errors.Join(failures...)
}

func automaticHAWork(snapshot cluster.HAOutageSnapshot, node cluster.NodeBoot) []haFailoverWork {
	var work []haFailoverWork
	for _, pending := range snapshot.PendingHandoffs {
		move := pending.Handoff
		if !move.HAAutomatic || pending.SourcePresent || (pending.DestinationBoot != nil && *pending.DestinationBoot != node) {
			continue
		}
		work = append(work, haFailoverWork{vm: move.Previous.VM, approvalID: move.HAApproval, reservation: move})
	}
	for _, outage := range snapshot.Outages {
		policy := outage.Protection
		if policy.Plan == nil || !policy.Plan.Automatic || !slices.Contains(outage.PresentDestinations, node) {
			continue
		}
		item := haFailoverWork{vm: policy.VM, approvalID: policy.OperationID}
		if policy.Plan.Staging != nil {
			item.definitionRevision = policy.Plan.DefinitionRevision
		}
		work = append(work, item)
	}
	return work
}

func applyAutomaticHA(ctx context.Context, node cluster.NodeBoot, work haFailoverWork) (*FailoverActivationResult, error) {
	report, err := ReportLocalHAReadiness(ctx, work.vm)
	if err != nil {
		return nil, err
	}
	if report.Destination != node || report.ApprovalID != work.approvalID ||
		(work.definitionRevision != "" && report.DefinitionRevision != work.definitionRevision) {
		return nil, cluster.ErrHAProtectionConflict
	}
	if work.reservation.Destination.NodeID != node.NodeID {
		placement, err := cluster.ReadHostAutomaticHAPlacement(ctx, work.vm)
		if err != nil {
			return nil, err
		}
		if placement.Destination == nil || *placement.Destination != node || placement.ApprovalID != work.approvalID {
			return nil, nil
		}
	}
	id := work.reservation.ID
	if id == "" {
		id = automaticHAHandoffID(work.vm, work.approvalID, work.definitionRevision)
	}
	result, err := RecoverApprovedVM(ctx, HAFailoverRecovery{
		VM: work.vm, ApprovalID: work.approvalID, HandoffID: id, RequirePlacement: true, automatic: true,
		expectedRevision: report.DefinitionRevision,
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func automaticHAHandoffID(vm cluster.VM, approvalID, revision string) string {
	key := "bbhyper-ha-failover/v1/" + vm.ClusterID + "/" + vm.ID + "/" + approvalID
	if revision != "" {
		key += "/" + revision
	}
	digest := sha256.Sum256([]byte(key))
	digest[6] = 0x80 | digest[6]&0x0f
	digest[8] = 0x80 | digest[8]&0x3f
	return fmt.Sprintf("%x-%x-%x-%x-%x", digest[:4], digest[4:6], digest[6:8], digest[8:10], digest[10:16])
}

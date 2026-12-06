package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// InitialOwnershipRegistration identifies the management job and the VM
// definition it reviewed, independently of the host boot chosen for the claim.
type InitialOwnershipRegistration struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
}

var ownershipDefinitionRevision = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (registration InitialOwnershipRegistration) valid() bool {
	return uuidPattern.MatchString(registration.ID) && ownershipDefinitionRevision.MatchString(registration.Revision)
}

func (s *OwnershipStore) registrationBoot(ctx context.Context, vm VM, nodeID string) (NodeBoot, clientv3.LeaseID, error) {
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	boot, lease, err := readHostPresence(probe, s.kv, s.clusterID, hostPresenceKey(vm.ClusterID, nodeID), nodeID)
	if err != nil {
		return NodeBoot{}, 0, err
	}
	if lease == clientv3.NoLease {
		return NodeBoot{}, 0, ErrLiveMigrationSourceBootUnconfirmed
	}
	return boot, lease, nil
}

func (s *OwnershipStore) readInitialOwner(ctx context.Context, claim Claim) (Ownership, int64, error) {
	current, revision, err := s.read(ctx, claim.VM)
	if errors.Is(err, ErrOwnershipMissing) {
		return Ownership{}, 0, nil
	}
	if err != nil {
		return Ownership{}, 0, err
	}
	if current.Claim != claim || current.Pending != nil || current.Fenced != nil {
		return Ownership{}, 0, ErrOwnershipConflict
	}
	return current, revision, nil
}

func (s *OwnershipStore) registerInitialOwner(ctx context.Context, claim Claim, registration *InitialOwnershipRegistration,
	protect func() error,
) error {
	boot, lease, err := s.registrationBoot(ctx, claim.VM, claim.Owner.NodeID)
	if err != nil {
		return err
	}
	if boot != claim.Owner {
		return ErrLiveMigrationSourceBootUnconfirmed
	}
	current, revision, err := s.readInitialOwner(ctx, claim)
	if err != nil {
		return err
	}
	if registration != nil && current.Registration != nil {
		if *current.Registration != *registration {
			return ErrOwnershipConflict
		}
		return nil
	}
	var checks []clientv3.Cmp
	if revision == 0 {
		placement, err := s.allowHostPlacement(ctx, claim.VM.ClusterID, claim.Owner.NodeID)
		if err != nil {
			return err
		}
		checks = append(checks, placement)
	}
	if err := protect(); err != nil || (revision != 0 && registration == nil) {
		return err
	}
	// A replaced or expired heartbeat must not authorize the old boot after
	// the local configuration has been protected.
	key := hostPresenceKey(claim.VM.ClusterID, claim.Owner.NodeID)
	heartbeat, _ := json.Marshal(boot)
	checks = append(checks,
		clientv3.Compare(clientv3.LeaseValue(key), "=", int64(lease)),
		clientv3.Compare(clientv3.Value(key), "=", string(heartbeat)))
	committed, err := s.write(ctx, Ownership{Claim: claim, Registration: registration}, revision, checks...)
	if err != nil || committed {
		return err
	}
	current, revision, err = s.readInitialOwner(ctx, claim)
	if err != nil {
		return err
	}
	if revision == 0 {
		if _, err := s.allowHostPlacement(ctx, claim.VM.ClusterID, claim.Owner.NodeID); err != nil {
			return err
		}
	}
	if revision == 0 || (registration != nil && current.Registration == nil) {
		return ErrLiveMigrationSourceBootUnconfirmed
	}
	if registration != nil && *current.Registration != *registration {
		return ErrOwnershipConflict
	}
	return nil
}

// An exact job receipt can be read even when the owner boot is no longer
// present. It confirms the registration, without authorizing another boot.
func (s *OwnershipStore) initialRegistrationReceipt(ctx context.Context, vm VM, nodeID string,
	registration InitialOwnershipRegistration,
) (Claim, error) {
	current, err := s.Observe(ctx, vm)
	if errors.Is(err, ErrOwnershipMissing) {
		return Claim{}, nil
	}
	if err != nil {
		return Claim{}, err
	}
	if current.Claim.Owner.NodeID != nodeID || current.Claim.Generation != 1 || current.Pending != nil || current.Fenced != nil {
		return Claim{}, ErrOwnershipConflict
	}
	if current.Registration == nil {
		return Claim{}, nil
	}
	if *current.Registration != registration {
		return Claim{}, ErrOwnershipConflict
	}
	return current.Claim, nil
}

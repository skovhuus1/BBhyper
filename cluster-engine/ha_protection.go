package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"virtualization-platform/storage-engine"
)

const (
	haProtectionPrefix = "/bbhyper/v1/ha-protection/"
	haOperationPrefix  = "/bbhyper/v1/ha-protection-actions/"
	maxHADestinations  = 32
	haPolicyPageSize   = 128
)

var (
	ErrHAProtectionInvalid  = errors.New("invalid VM HA protection request")
	ErrHAProtectionConflict = errors.New("the VM HA policy or its ownership changed")
	ErrHASourceUnconfirmed  = errors.New("quorum could not confirm the source VM owner's current boot")
	haDefinitionRevision    = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type HAPlan struct {
	Source             Claim               `json:"source"`
	DefinitionRevision string              `json:"definitionRevision"`
	Volume             storage.VMVolumeRef `json:"volume"`
	DiskBytes          uint64              `json:"diskBytes"`
	Destinations       []string            `json:"destinations"`
	Automatic          bool                `json:"automatic,omitempty"`
	Resources          HAResources         `json:"resources,omitzero"`
	GuestUplinkSlots   uint16              `json:"guestUplinkSlots,omitempty"`
	Staging            *HAStagingAnchor    `json:"staging,omitempty"`
}

// HAStagingAnchor identifies the original definition held by the approved
// destinations when an effective quorum plan follows the same source node
// through planned Linux restarts.
type HAStagingAnchor struct {
	Source   Claim  `json:"source"`
	Revision string `json:"revision"`
}

func (anchor HAStagingAnchor) ValidFor(next Claim) bool {
	return anchor.Source.Valid() && next.Valid() && anchor.Source.VM == next.VM &&
		anchor.Source.Owner.NodeID == next.Owner.NodeID && anchor.Source.Owner.BootID != next.Owner.BootID &&
		anchor.Source.Generation < next.Generation && haDefinitionRevision.MatchString(anchor.Revision)
}

type HAProtection struct {
	VM          VM      `json:"vm"`
	Generation  uint64  `json:"generation"`
	OperationID string  `json:"operationId,omitempty"`
	Plan        *HAPlan `json:"plan,omitempty"`
}

type HAProtectionChange struct {
	VM                 VM
	OperationID        string
	ExpectedGeneration uint64
	Plan               *HAPlan
}

func (request HAProtectionChange) Valid() bool {
	return request.VM.valid() && uuidPattern.MatchString(request.OperationID) &&
		request.ExpectedGeneration < math.MaxUint64 && (request.Plan == nil || request.Plan.valid(request.VM))
}

func (plan HAPlan) valid(vm VM) bool {
	if plan.Staging != nil || !plan.Source.Valid() || plan.Source.VM != vm || plan.Source.Generation == math.MaxUint64 ||
		(plan.Resources != (HAResources{}) && !plan.Resources.valid()) ||
		!haDefinitionRevision.MatchString(plan.DefinitionRevision) || !plan.Volume.Valid() ||
		plan.DiskBytes == 0 || plan.DiskBytes > math.MaxInt64 || plan.DiskBytes%512 != 0 ||
		len(plan.Destinations) == 0 || len(plan.Destinations) > maxHADestinations {
		return false
	}
	seen := map[string]bool{plan.Source.Owner.NodeID: true}
	for _, id := range plan.Destinations {
		if !uuidPattern.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func (policy HAProtection) valid(vm VM) bool {
	return policy.VM == vm && policy.Generation > 0 && uuidPattern.MatchString(policy.OperationID) &&
		(policy.Plan == nil || policy.Plan.valid(vm))
}

func (policy HAProtection) matches(other HAProtection) bool {
	if policy.VM != other.VM || policy.Generation != other.Generation || policy.OperationID != other.OperationID {
		return false
	}
	a, b := policy.Plan, other.Plan
	if a == nil || b == nil {
		return a == b
	}
	return a.Source == b.Source && a.DefinitionRevision == b.DefinitionRevision && a.Volume == b.Volume &&
		a.DiskBytes == b.DiskBytes && a.Automatic == b.Automatic && a.Resources == b.Resources &&
		a.GuestUplinkSlots == b.GuestUplinkSlots && slices.Equal(a.Destinations, b.Destinations)
}

func haProtectionKey(vm VM) string { return haProtectionPrefix + vm.ClusterID + "/" + vm.ID }

// Commit the latest policy and the operation receipt in the same quorum
// transaction. A lost response can be recovered after later policy changes.
func (s *OwnershipStore) changeHAProtection(ctx context.Context, request HAProtectionChange) (HAProtection, error) {
	for attempt := 0; attempt < 4; attempt++ {
		result, err := s.applyHAProtection(ctx, request)
		if !errors.Is(err, errHAAdmissionChanged) {
			return result, err
		}
	}
	return HAProtection{}, ErrHAAdmissionConflict
}

func (s *OwnershipStore) applyHAProtection(ctx context.Context, request HAProtectionChange) (HAProtection, error) {
	if !request.Valid() {
		return HAProtection{}, ErrHAProtectionInvalid
	}
	vm := request.VM
	pending := HAProtection{VM: vm, OperationID: request.OperationID, Generation: request.ExpectedGeneration + 1, Plan: request.Plan}
	policyKey := haProtectionKey(vm)
	receiptKey := haOperationPrefix + vm.ClusterID + "/" + request.OperationID
	readReceipt := func() (HAProtection, bool, error) {
		receipt, revision, err := s.readHAProtection(ctx, vm, receiptKey)
		if err == nil && revision != 0 && !receipt.matches(pending) {
			if pending.Plan == nil || receipt.Plan == nil || receipt.Plan.Resources != (HAResources{}) {
				return HAProtection{}, false, ErrHAProtectionConflict
			}
			// A receipt created before resource measurement still identifies
			// the original approval. A new approval can supply its workload.
			legacy := pending
			plan := *legacy.Plan
			plan.Resources = HAResources{}
			legacy.Plan = &plan
			if !receipt.matches(legacy) {
				return HAProtection{}, false, ErrHAProtectionConflict
			}
		}
		return receipt, revision != 0, err
	}
	receipt, recorded, err := readReceipt()
	if err != nil {
		return HAProtection{}, err
	}
	if recorded {
		return receipt, nil
	}
	reconcile := func(otherwise error) (HAProtection, error) {
		receipt, recorded, err := readReceipt()
		if err != nil {
			return HAProtection{}, err
		}
		if recorded {
			return receipt, nil
		}
		return HAProtection{}, otherwise
	}

	latest, policyRevision, err := s.readHAProtection(ctx, vm, policyKey)
	if err != nil {
		return HAProtection{}, err
	}
	if latest.Generation != request.ExpectedGeneration || (latest.Plan == nil && pending.Plan == nil) {
		return reconcile(ErrHAProtectionConflict)
	}
	current, ownershipRevision, err := s.read(ctx, vm)
	if err != nil {
		return HAProtection{}, err
	}
	if current.Pending != nil || (current.Fenced != nil && current.Fenced.Handoff.HAApproval == latest.OperationID &&
		latest.Plan != nil && !current.HAStartConfirmed) {
		return reconcile(ErrOwnershipInHandoff)
	}
	checks := []clientv3.Cmp{
		clientv3.Compare(clientv3.ModRevision(policyKey), "=", policyRevision),
		clientv3.Compare(clientv3.ModRevision(vm.key()), "=", ownershipRevision),
		clientv3.Compare(clientv3.Version(receiptKey), "=", 0),
	}
	if plan := pending.Plan; plan != nil {
		if current.Claim != plan.Source {
			return reconcile(ErrHAProtectionConflict)
		}
		source := current.Claim.Owner
		key := hostPresenceKey(vm.ClusterID, source.NodeID)
		probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
		node, lease, err := readHostPresence(probe, s.kv, s.clusterID, key, source.NodeID)
		cancel()
		if err != nil {
			return HAProtection{}, err
		}
		if node != source || lease == clientv3.NoLease {
			return reconcile(ErrHASourceUnconfirmed)
		}
		value, err := json.Marshal(node)
		if err != nil {
			return HAProtection{}, err
		}
		checks = append(checks, clientv3.Compare(clientv3.LeaseValue(key), "=", int64(lease)),
			clientv3.Compare(clientv3.Value(key), "=", string(value)))
	}
	admission, admissionBody, err := s.guardHAApproval(ctx, pending)
	if err != nil {
		return reconcile(err)
	}
	admissionKey := haAdmissionKey(vm.ClusterID)
	checks = append(checks, clientv3.Compare(clientv3.ModRevision(admissionKey), "=", admission.revision))
	body, err := json.Marshal(pending)
	if err != nil {
		return HAProtection{}, err
	}
	write, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	commit := []clientv3.Op{clientv3.OpPut(policyKey, string(body)), clientv3.OpPut(receiptKey, string(body)),
		clientv3.OpPut(admissionKey, string(admissionBody))}
	if admission.admission.Plan != nil {
		commit = append(commit, clientv3.OpPut(haTakeoverAdmissionKey(vm.ClusterID), string(admissionBody)))
	}
	result, err := s.kv.Txn(write).If(checks...).Then(commit...).Commit()
	if err != nil {
		return HAProtection{}, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID {
		return HAProtection{}, ErrConsensusIdentity
	}
	if !result.Succeeded {
		current, err := s.readHAAdmission(ctx, vm.ClusterID)
		if err != nil {
			return reconcile(err)
		}
		if current.revision != admission.revision {
			return reconcile(errHAAdmissionChanged)
		}
		return reconcile(ErrHAProtectionConflict)
	}
	return pending, nil
}

func (s *OwnershipStore) readHAProtection(ctx context.Context, vm VM, key string) (HAProtection, int64, error) {
	if !vm.valid() {
		return HAProtection{}, 0, ErrHAProtectionInvalid
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	reply, err := s.kv.Get(probe, key)
	if err != nil {
		return HAProtection{}, 0, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if reply.Header == nil || reply.Header.ClusterId != s.clusterID {
		return HAProtection{}, 0, ErrConsensusIdentity
	}
	if len(reply.Kvs) == 0 {
		return HAProtection{VM: vm}, 0, nil
	}
	if len(reply.Kvs) != 1 {
		return HAProtection{}, 0, ErrHAProtectionConflict
	}
	entry := reply.Kvs[0]
	policy, err := decodeHAProtection(entry, vm, key)
	if err != nil {
		return HAProtection{}, 0, err
	}
	return policy, entry.ModRevision, nil
}

func decodeHAProtection(entry *mvccpb.KeyValue, vm VM, key string) (HAProtection, error) {
	var policy HAProtection
	if entry == nil || string(entry.Key) != key || entry.ModRevision <= 0 || entry.Lease != 0 ||
		len(entry.Value) > 4096 || json.Unmarshal(entry.Value, &policy) != nil || !policy.valid(vm) {
		return HAProtection{}, ErrHAProtectionConflict
	}
	return policy, nil
}

func (s *OwnershipStore) listHAProtection(ctx context.Context, clusterID string) ([]HAProtection, error) {
	policies, _, err := s.readHAProtectionSnapshot(ctx, clusterID)
	return policies, err
}

func (s *OwnershipStore) readHAProtectionSnapshot(ctx context.Context, clusterID string) ([]HAProtection, int64, error) {
	return s.readHAProtectionsAt(ctx, clusterID, 0)
}

func (s *OwnershipStore) readHAProtectionsAt(ctx context.Context, clusterID string, revision int64) ([]HAProtection, int64, error) {
	if !uuidPattern.MatchString(clusterID) {
		return nil, 0, ErrHAProtectionInvalid
	}
	prefix := haProtectionPrefix + clusterID + "/"
	start, end := prefix, clientv3.GetPrefixRangeEnd(prefix)
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	policies := make([]HAProtection, 0)
	for {
		options := []clientv3.OpOption{clientv3.WithRange(end), clientv3.WithLimit(haPolicyPageSize),
			clientv3.WithSort(clientv3.SortByKey, clientv3.SortAscend)}
		if revision != 0 {
			options = append(options, clientv3.WithRev(revision))
		}
		result, err := s.kv.Get(probe, start, options...)
		if err != nil {
			return nil, 0, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
		}
		if result.Header == nil || result.Header.ClusterId != s.clusterID || result.Header.Revision <= 0 {
			return nil, 0, ErrConsensusIdentity
		}
		if revision == 0 {
			revision = result.Header.Revision
		}
		last := ""
		for _, entry := range result.Kvs {
			if entry == nil {
				return nil, 0, ErrHAProtectionConflict
			}
			key := string(entry.Key)
			if key < start || key <= last {
				return nil, 0, ErrHAProtectionConflict
			}
			last = key
			if key == haTakeoverAdmissionKey(clusterID) {
				continue
			}
			id, ok := strings.CutPrefix(key, prefix)
			if !ok || !uuidPattern.MatchString(id) {
				return nil, 0, ErrHAProtectionConflict
			}
			policy, err := decodeHAProtection(entry, VM{ClusterID: clusterID, ID: id}, key)
			if err != nil {
				return nil, 0, err
			}
			if policy.Plan != nil {
				policies = append(policies, policy)
			}
		}
		if !result.More {
			return policies, revision, nil
		}
		if last == "" {
			return nil, 0, ErrHAProtectionConflict
		}
		start = last + "\x00"
	}
}

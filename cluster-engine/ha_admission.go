package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

const (
	haAdmissionPrefix          = "/bbhyper/v1/ha-admission/"
	haAdmissionOperationPrefix = "/bbhyper/v1/ha-admission-actions/"
	maxHAAdmissionBytes        = 128 << 10
)

var errHAAdmissionChanged = errors.New("HA admission snapshot changed while evaluating the workload")

func haAdmissionKey(clusterID string) string { return haAdmissionPrefix + clusterID }

func haTakeoverAdmissionKey(clusterID string) string {
	return haProtectionPrefix + clusterID + "/~admission"
}

type HAAdmission struct {
	ClusterID   string           `json:"clusterId"`
	Generation  uint64           `json:"generation"`
	OperationID string           `json:"operationId,omitempty"`
	Plan        *HAAdmissionPlan `json:"plan,omitempty"`
}

type HAAdmissionChange struct {
	ClusterID          string
	OperationID        string
	ExpectedGeneration uint64
	Plan               *HAAdmissionPlan
}

type HAAdmissionStatus struct {
	Admission      HAAdmission        `json:"admission"`
	QuorumRevision int64              `json:"quorumRevision"`
	Report         *HAAdmissionReport `json:"report,omitempty"`
}

func (request HAAdmissionChange) Valid() bool {
	return uuidPattern.MatchString(request.ClusterID) && uuidPattern.MatchString(request.OperationID) &&
		request.ExpectedGeneration < math.MaxUint64 && (request.Plan == nil || request.Plan.valid())
}

func (entry HAAdmission) valid(clusterID string) bool {
	if entry.ClusterID != clusterID {
		return false
	}
	if entry.Generation == 0 {
		return entry.OperationID == "" && entry.Plan == nil
	}
	return uuidPattern.MatchString(entry.OperationID) && (entry.Plan == nil || entry.Plan.valid())
}

func (entry HAAdmission) matches(other HAAdmission) bool {
	if entry.ClusterID != other.ClusterID || entry.Generation != other.Generation || entry.OperationID != other.OperationID {
		return false
	}
	a, b := entry.Plan, other.Plan
	if a == nil || b == nil {
		return a == b
	}
	return a.Failures == b.Failures && slices.Equal(a.Hosts, b.Hosts)
}

type haAdmissionSnapshot struct {
	admission      HAAdmission
	revision       int64
	quorumRevision int64
}

func (s *OwnershipStore) readHAAdmission(ctx context.Context, clusterID string) (haAdmissionSnapshot, error) {
	return s.readHAAdmissionRecord(ctx, clusterID, haAdmissionKey(clusterID))
}

func (s *OwnershipStore) readHAAdmissionRecord(ctx context.Context, clusterID, key string) (haAdmissionSnapshot, error) {
	if !uuidPattern.MatchString(clusterID) {
		return haAdmissionSnapshot{}, ErrHAAdmissionInvalid
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	reply, err := s.kv.Get(probe, key)
	if err != nil {
		return haAdmissionSnapshot{}, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if reply.Header == nil || reply.Header.ClusterId != s.clusterID || reply.Header.Revision <= 0 || len(reply.Kvs) > 1 {
		return haAdmissionSnapshot{}, ErrConsensusIdentity
	}
	result := haAdmissionSnapshot{admission: HAAdmission{ClusterID: clusterID}, quorumRevision: reply.Header.Revision}
	if len(reply.Kvs) == 0 {
		return result, nil
	}
	record := reply.Kvs[0]
	var admission HAAdmission
	if record == nil || string(record.Key) != key || record.Lease != 0 || record.ModRevision <= 0 ||
		len(record.Value) > maxHAAdmissionBytes || json.Unmarshal(record.Value, &admission) != nil ||
		!admission.valid(clusterID) {
		return haAdmissionSnapshot{}, ErrHAAdmissionInvalid
	}
	result.admission = admission
	result.revision = record.ModRevision
	return result, nil
}

func (s *OwnershipStore) observeHAAdmission(ctx context.Context, clusterID string) (HAAdmissionStatus, error) {
	snapshot, err := s.readHAAdmission(ctx, clusterID)
	if err != nil {
		return HAAdmissionStatus{}, err
	}
	status := HAAdmissionStatus{Admission: snapshot.admission, QuorumRevision: snapshot.quorumRevision}
	if plan := snapshot.admission.Plan; plan != nil {
		report, err := s.assessHAAdmissionSnapshot(ctx, *plan, snapshot, HAProtection{})
		if err != nil {
			return HAAdmissionStatus{}, err
		}
		status.Report = &report
	}
	return status, nil
}

func (s *OwnershipStore) changeHAAdmission(ctx context.Context, request HAAdmissionChange) (HAAdmission, error) {
	if !request.Valid() {
		return HAAdmission{}, ErrHAAdmissionInvalid
	}
	next := HAAdmission{ClusterID: request.ClusterID, OperationID: request.OperationID,
		Generation: request.ExpectedGeneration + 1}
	if request.Plan != nil {
		plan := *request.Plan
		plan.Hosts = slices.Clone(plan.Hosts)
		slices.SortFunc(plan.Hosts, func(a, b HAHostBudget) int { return strings.Compare(a.NodeID, b.NodeID) })
		next.Plan = &plan
	}
	body, err := json.Marshal(next)
	if err != nil {
		return HAAdmission{}, err
	}
	if len(body) > maxHAAdmissionBytes {
		return HAAdmission{}, ErrHAAdmissionInvalid
	}
	receiptKey := haAdmissionOperationPrefix + request.ClusterID + "/" + request.OperationID
	for attempt := 0; attempt < 4; attempt++ {
		receipt, err := s.readHAAdmissionRecord(ctx, request.ClusterID, receiptKey)
		if err != nil {
			return HAAdmission{}, err
		}
		if receipt.revision != 0 {
			if receipt.admission.matches(next) {
				return receipt.admission, nil
			}
			return HAAdmission{}, ErrHAAdmissionConflict
		}
		current, err := s.readHAAdmission(ctx, request.ClusterID)
		if err != nil {
			return HAAdmission{}, err
		}
		if current.admission.OperationID == next.OperationID && current.admission.matches(next) {
			return current.admission, nil
		}
		if current.admission.Generation != request.ExpectedGeneration || (next.Plan == nil && current.admission.Plan == nil) {
			return HAAdmission{}, ErrHAAdmissionConflict
		}
		if next.Plan != nil {
			report, err := s.assessHAAdmissionSnapshot(ctx, *next.Plan, current, HAProtection{})
			if err != nil {
				return HAAdmission{}, err
			}
			if !report.Covered {
				return HAAdmission{}, &HAAdmissionError{Report: report}
			}
		}
		confirmed, err := s.writeHAAdmission(ctx, current, receiptKey, body, next.Plan != nil)
		if err != nil {
			return HAAdmission{}, err
		}
		if confirmed {
			return next, nil
		}
	}
	return HAAdmission{}, ErrHAAdmissionConflict
}

func (s *OwnershipStore) writeHAAdmission(ctx context.Context, current haAdmissionSnapshot, receiptKey string, body []byte, enabled bool) (bool, error) {
	key := haAdmissionKey(current.admission.ClusterID)
	activeKey := haTakeoverAdmissionKey(current.admission.ClusterID)
	active := clientv3.OpDelete(activeKey)
	if enabled {
		active = clientv3.OpPut(activeKey, string(body))
	}
	write, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	reply, err := s.kv.Txn(write).If(clientv3.Compare(clientv3.ModRevision(key), "=", current.revision),
		clientv3.Compare(clientv3.Version(receiptKey), "=", 0)).
		Then(clientv3.OpPut(key, string(body)), clientv3.OpPut(receiptKey, string(body)), active).Commit()
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if reply.Header == nil || reply.Header.ClusterId != s.clusterID {
		return false, ErrConsensusIdentity
	}
	return reply.Succeeded, nil
}

// assessHAAdmissionSnapshot evaluates all protections from the revision that
// established the admission snapshot, with an optional prospective change.
func (s *OwnershipStore) assessHAAdmissionSnapshot(ctx context.Context, plan HAAdmissionPlan,
	snapshot haAdmissionSnapshot, incoming HAProtection,
) (HAAdmissionReport, error) {
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	active, _, err := s.readHAProtectionsAt(probe, snapshot.admission.ClusterID, snapshot.quorumRevision)
	if err != nil {
		return HAAdmissionReport{}, err
	}
	if incoming.Plan != nil {
		active = slices.DeleteFunc(active, func(policy HAProtection) bool { return policy.VM == incoming.VM })
		active = append(active, incoming)
	}
	return assessHAAdmission(probe, plan, active)
}

// HA approval changes rewrite the admission record even with admission
// disabled. This serializes proposals with each other and with enabling or
// updating a capacity plan, without requiring scoped guest credentials to
// write the administrative policy.
func (s *OwnershipStore) guardHAApproval(ctx context.Context, policy HAProtection) (haAdmissionSnapshot, []byte, error) {
	current, err := s.readHAAdmission(ctx, policy.VM.ClusterID)
	if err != nil {
		return haAdmissionSnapshot{}, nil, err
	}
	if policy.Plan != nil && current.admission.Plan != nil {
		report, err := s.assessHAAdmissionSnapshot(ctx, *current.admission.Plan, current, policy)
		if err != nil {
			return haAdmissionSnapshot{}, nil, err
		}
		if !report.Covered {
			return haAdmissionSnapshot{}, nil, &HAAdmissionError{Report: report}
		}
	}
	body, err := json.Marshal(current.admission)
	return current, body, err
}

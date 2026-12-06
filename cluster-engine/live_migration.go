package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

var (
	ErrLiveMigrationCancelling = errors.New("the live migration is being cancelled")
	ErrLiveMigrationCancelled  = errors.New("the live migration operation was cancelled")
	ErrLiveMigrationCutover    = errors.New("the live migration has entered cutover")

	ErrLiveMigrationNotReady                = errors.New("the live migration source has not confirmed readiness for cutover")
	ErrLiveMigrationCancellationUnconfirmed = errors.New("both hosts must confirm live migration cancellation")
	ErrLiveMigrationSourceBootUnconfirmed   = errors.New("quorum could not confirm the selected source boot")
	ErrLiveMigrationTargetBootUnconfirmed   = errors.New("quorum could not confirm the selected destination boot")
)

const liveMigrationPrefix = "/bbhyper/v1/live-migrations/"

var liveMigrationSourceEvidence = regexp.MustCompile(`^live-source-retired:[0-9a-f]{32}$`)

type liveMigrationPhase string

const (
	liveMigrationReserved   liveMigrationPhase = "reserved"
	liveMigrationCutover    liveMigrationPhase = "cutover"
	liveMigrationCancelling liveMigrationPhase = "cancelling"
	liveMigrationCancelled  liveMigrationPhase = "cancelled"
	liveMigrationCommitted  liveMigrationPhase = "committed"
)

type liveMigrationRecord struct {
	Handoff Handoff            `json:"handoff"`
	Phase   liveMigrationPhase `json:"phase"`
}

type liveMigrationState struct {
	ownership         Ownership
	ownershipRevision int64
	record            liveMigrationRecord
	recordRevision    int64
}

// ValidForLiveMigration checks the shared handoff constraints before a request
// is sent to a compute host or submitted to quorum.
func (move Handoff) ValidForLiveMigration() bool {
	return move.LiveMigration && move.valid()
}

func (move Handoff) liveMigrationKey() string {
	return liveMigrationPrefix + move.Previous.VM.ClusterID + "/" + move.Previous.VM.ID + "/" + move.ID
}

func (state liveMigrationState) pending(move Handoff) bool {
	return state.ownership.Claim == move.Previous &&
		state.ownership.Pending != nil && *state.ownership.Pending == move
}

// ReserveLiveMigration prevents another handoff or a new VM start while the
// existing QEMU process continues to run and the target is prepared.
func (s *OwnershipStore) ReserveLiveMigration(ctx context.Context, move Handoff) error {
	state, err := s.readLiveMigration(ctx, move)
	if err != nil {
		return err
	}
	switch state.record.Phase {
	case liveMigrationReserved:
		if state.pending(move) {
			return nil
		}
	case liveMigrationCutover, liveMigrationCommitted:
		return ErrLiveMigrationCutover
	case liveMigrationCancelling:
		return ErrLiveMigrationCancelling
	case liveMigrationCancelled:
		return ErrLiveMigrationCancelled
	case "":
		if state.ownership.Claim == move.Previous && state.ownership.Pending == nil &&
			(state.ownership.Fenced == nil || state.ownership.Fenced.Handoff.ID != move.ID) {
			hosts, err := s.compareLiveMigrationHosts(ctx, move)
			if err != nil {
				return err
			}
			state.ownership.Pending = &move
			err = s.writeLiveMigration(ctx, state, move, liveMigrationReserved, hosts...)
			if !errors.Is(err, ErrOwnershipConflict) {
				return err
			}
			latest, readErr := s.readLiveMigration(ctx, move)
			if readErr != nil {
				return errors.Join(err, readErr)
			}
			if latest.record.Phase == liveMigrationReserved && latest.pending(move) {
				return nil
			}
			_, placementErr := s.allowHostPlacement(ctx, move.Previous.VM.ClusterID, move.Destination.NodeID)
			return errors.Join(err, placementErr)
		}
	}
	return ErrOwnershipConflict
}

// SealLiveMigrationCutover closes cancellation after the trusted source
// confirms QEMU is stopped at the switchover barrier. A simultaneous
// cancellation invalidates this decision through the same revision check.
func (s *OwnershipStore) SealLiveMigrationCutover(ctx context.Context, move Handoff, ready func(context.Context, Handoff) error) error {
	state, err := s.readLiveMigration(ctx, move)
	if err != nil {
		return err
	}
	if state.record.Phase == liveMigrationCancelled {
		return ErrLiveMigrationCancelled
	}
	if state.record.Phase == liveMigrationCancelling {
		return ErrLiveMigrationCancelling
	}
	if !state.pending(move) {
		return ErrOwnershipConflict
	}
	switch state.record.Phase {
	case liveMigrationCutover:
		return nil
	case liveMigrationReserved:
		if ready == nil {
			return ErrLiveMigrationNotReady
		}
		if err := ready(ctx, move); err != nil {
			return fmt.Errorf("%w: %w", ErrLiveMigrationNotReady, err)
		}
		return s.writeLiveMigration(ctx, state, move, liveMigrationCutover)
	default:
		return ErrOwnershipConflict
	}
}

// BeginLiveMigrationCancellation prevents cutover before the destination is discarded.
func (s *OwnershipStore) BeginLiveMigrationCancellation(ctx context.Context, move Handoff) error {
	state, err := s.readLiveMigration(ctx, move)
	if err != nil {
		return err
	}
	switch state.record.Phase {
	case liveMigrationCancelled:
		return nil
	case liveMigrationCutover, liveMigrationCommitted:
		return ErrLiveMigrationCutover
	case liveMigrationCancelling:
		if state.pending(move) {
			return nil
		}
	case liveMigrationReserved:
		if state.pending(move) {
			return s.writeLiveMigration(ctx, state, move, liveMigrationCancelling)
		}
	case "":
		// A reserve request may still be in flight even though the controller
		// never received its response. A terminal record excludes that write
		// without altering another operation's claim or pending handoff.
		if pending := state.ownership.Pending; pending == nil || pending.ID != move.ID {
			return s.writeLiveMigration(ctx, state, move, liveMigrationCancelled)
		}
	}
	return ErrOwnershipConflict
}

// CancelLiveMigration releases the reservation after the trusted source and
// destination adapters confirm cancellation for the exact operation. It retains
// the operation ID so an old request cannot start again.
func (s *OwnershipStore) CancelLiveMigration(ctx context.Context, move Handoff, cancelSource, discardDestination func(context.Context, Handoff) error) error {
	state, err := s.readLiveMigration(ctx, move)
	if err != nil {
		return err
	}
	switch state.record.Phase {
	case liveMigrationCancelled:
		return nil
	case liveMigrationCutover, liveMigrationCommitted:
		return ErrLiveMigrationCutover
	case liveMigrationCancelling:
		if state.pending(move) {
			if cancelSource == nil || discardDestination == nil {
				return ErrLiveMigrationCancellationUnconfirmed
			}
			if err := cancelSource(ctx, move); err != nil {
				return fmt.Errorf("%w: source: %w", ErrLiveMigrationCancellationUnconfirmed, err)
			}
			if err := discardDestination(ctx, move); err != nil {
				return fmt.Errorf("%w: destination: %w", ErrLiveMigrationCancellationUnconfirmed, err)
			}
			state.ownership.Pending = nil
			return s.writeLiveMigration(ctx, state, move, liveMigrationCancelled)
		}
	}
	return ErrOwnershipConflict
}

// CommitLiveMigration establishes a new writer only after the trusted source
// adapter has confirmed that the exact source boot and VM cannot resume writes.
// A retry must obtain the same proof until quorum confirms the commit.
func (s *OwnershipStore) CommitLiveMigration(ctx context.Context, move Handoff, fencer Fencer) (Claim, error) {
	if fencer == nil {
		return Claim{}, ErrOwnershipConflict
	}
	state, err := s.readLiveMigration(ctx, move)
	if err != nil {
		return Claim{}, err
	}
	if state.record.Phase == liveMigrationCommitted && state.ownership.completed(move) {
		return state.ownership.Claim, nil
	}
	if state.record.Phase != liveMigrationCutover || !state.pending(move) {
		return Claim{}, ErrOwnershipConflict
	}
	proof, err := fencer.Fence(ctx, move)
	if err != nil {
		return Claim{}, fmt.Errorf("%w: %w", ErrFencingUnconfirmed, err)
	}
	if proof.Handoff != move || !proof.valid() || !liveMigrationSourceEvidence.MatchString(proof.Evidence) {
		return Claim{}, ErrFencingUnconfirmed
	}
	claim := move.nextClaim()
	state.ownership = Ownership{Claim: claim, Fenced: &proof}
	if err := s.writeLiveMigration(ctx, state, move, liveMigrationCommitted); err != nil {
		return Claim{}, err
	}
	return claim, nil
}

func (s *OwnershipStore) readLiveMigration(ctx context.Context, move Handoff) (liveMigrationState, error) {
	if !move.ValidForLiveMigration() {
		return liveMigrationState{}, ErrOwnershipConflict
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	vm := move.Previous.VM
	key := move.liveMigrationKey()
	result, err := s.kv.Txn(probe).Then(clientv3.OpGet(vm.key()), clientv3.OpGet(key)).Commit()
	if err != nil {
		return liveMigrationState{}, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID {
		return liveMigrationState{}, ErrConsensusIdentity
	}
	if len(result.Responses) != 2 || result.Responses[0].GetResponseRange() == nil || result.Responses[1].GetResponseRange() == nil {
		return liveMigrationState{}, ErrOwnershipConflict
	}
	ownership, revision, err := decodeOwnership(vm, result.Responses[0].GetResponseRange().Kvs)
	if err != nil {
		return liveMigrationState{}, err
	}
	state := liveMigrationState{ownership: ownership, ownershipRevision: revision}
	records := result.Responses[1].GetResponseRange().Kvs
	if len(records) == 0 {
		return state, nil
	}
	kv := records[0]
	if len(records) != 1 || kv == nil || string(kv.Key) != key || kv.ModRevision <= 0 ||
		kv.Lease != 0 || len(kv.Value) > 4096 || json.Unmarshal(kv.Value, &state.record) != nil ||
		state.record.Handoff != move {
		return liveMigrationState{}, ErrOwnershipConflict
	}
	switch state.record.Phase {
	case liveMigrationReserved, liveMigrationCutover, liveMigrationCancelling, liveMigrationCancelled, liveMigrationCommitted:
		state.recordRevision = kv.ModRevision
	default:
		return liveMigrationState{}, ErrOwnershipConflict
	}
	return state, nil
}

func (s *OwnershipStore) writeLiveMigration(ctx context.Context, state liveMigrationState, move Handoff, phase liveMigrationPhase,
	conditions ...clientv3.Cmp,
) error {
	record, err := json.Marshal(liveMigrationRecord{Handoff: move, Phase: phase})
	if err != nil {
		return err
	}
	key := move.liveMigrationKey()
	conditions = append(conditions, clientv3.Compare(clientv3.ModRevision(key), "=", state.recordRevision))
	written, err := s.writeOwnership(ctx, state.ownership, state.ownershipRevision,
		[]clientv3.Op{clientv3.OpPut(key, string(record))}, conditions...)
	if err != nil {
		return err
	}
	if !written {
		return ErrOwnershipConflict
	}
	return nil
}

// compareLiveMigrationHosts ties the new reservation to both observed leases.
// The write compares their revisions alongside the VM's current ownership,
// so deleting or replacing either heartbeat invalidates the reservation.
func (s *OwnershipStore) compareLiveMigrationHosts(ctx context.Context, move Handoff) ([]clientv3.Cmp, error) {
	hosts := []struct {
		boot NodeBoot
		err  error
	}{
		{move.Previous.Owner, ErrLiveMigrationSourceBootUnconfirmed},
		{move.Destination, ErrLiveMigrationTargetBootUnconfirmed},
	}
	operations := make([]clientv3.Op, 0, len(hosts)+1)
	keys := make([]string, 0, len(hosts))
	for _, host := range hosts {
		key := hostPresenceKey(move.Previous.VM.ClusterID, host.boot.NodeID)
		keys = append(keys, key)
		operations = append(operations, clientv3.OpGet(key))
	}
	placementKey := hostPlacementKey(move.Previous.VM.ClusterID, move.Destination.NodeID)
	operations = append(operations, clientv3.OpGet(placementKey))
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	result, err := s.readLiveMigrationHostRanges(probe, operations...)
	if err != nil {
		return nil, err
	}
	checks := make([]clientv3.Cmp, 0, len(hosts))
	for i, host := range hosts {
		response := result.Responses[i].GetResponseRange()
		observed, lease, err := decodeHostPresence(response.Kvs, keys[i], host.boot.NodeID)
		if err != nil {
			return nil, err
		}
		revision := recordRevision(response.Kvs)
		if lease == clientv3.NoLease || observed != host.boot || revision <= 0 {
			return nil, host.err
		}
		checks = append(checks, clientv3.Compare(clientv3.ModRevision(keys[i]), "=", revision))
	}
	placement := result.Responses[len(hosts)].GetResponseRange().Kvs
	state, err := decodeHostPlacement(placementKey, placement)
	if err != nil {
		return nil, err
	}
	if state.Paused {
		return nil, ErrHostPlacementPaused
	}
	return append(checks, clientv3.Compare(clientv3.ModRevision(placementKey), "=", recordRevision(placement))), nil
}

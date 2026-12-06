package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

var (
	ErrHostPlacementPaused      = errors.New("the host is not accepting new cluster placements")
	ErrHostPlacementChanged     = errors.New("the host placement setting has changed")
	ErrHostPlacementUnconfirmed = errors.New("quorum could not confirm the host's current boot for a placement change")
)

type HostPlacement struct {
	Paused   bool   `json:"paused"`
	Revision string `json:"revision"`
}

type HostPlacementChange struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	Paused   bool   `json:"paused"`
}

func (input HostPlacementChange) Valid() bool {
	return uuidPattern.MatchString(input.ID) && input.ID != input.Revision &&
		(input.Revision == "" || uuidPattern.MatchString(input.Revision))
}

func hostPlacementPrefix(clusterID string) string {
	return hostPresencePrefix + clusterID + "/~placement/"
}

func hostPlacementKey(clusterID, node string) string { return hostPlacementPrefix(clusterID) + node }

func (authority *LiveMigrationAuthority) HostPlacement(ctx context.Context, node string) (HostPlacement, error) {
	if !uuidPattern.MatchString(node) {
		return HostPlacement{}, ErrOwnershipConflict
	}
	state, _, err := authority.store.readHostPlacement(ctx, authority.scope.ClusterID, node)
	return state, err
}

// ChangeHostPlacement persists admission for a node across management
// restarts and Linux boots. Reservations already made for this host keep
// their original authorization, so an operator can see their result.
func (authority *LiveMigrationAuthority) ChangeHostPlacement(ctx context.Context, node string, input HostPlacementChange) (HostPlacement, error) {
	if !uuidPattern.MatchString(node) || !input.Valid() {
		return HostPlacement{}, ErrOwnershipConflict
	}
	clusterID := authority.scope.ClusterID
	store := authority.store
	current, revision, err := store.readHostPlacement(ctx, clusterID, node)
	if err != nil {
		return HostPlacement{}, err
	}
	next := HostPlacement{Paused: input.Paused, Revision: input.ID}
	if current == next {
		return current, nil
	}
	if current.Revision != input.Revision || current.Paused == input.Paused {
		return HostPlacement{}, ErrHostPlacementChanged
	}
	key := hostPlacementKey(clusterID, node)
	checks := []clientv3.Cmp{clientv3.Compare(clientv3.ModRevision(key), "=", revision)}
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	if input.Paused {
		presence := hostPresenceKey(clusterID, node)
		boot, lease, err := readHostPresence(probe, store.kv, store.clusterID, presence, node)
		if err != nil || lease == clientv3.NoLease {
			return HostPlacement{}, errors.Join(ErrHostPlacementUnconfirmed, err)
		}
		body, _ := json.Marshal(boot)
		checks = append(checks, clientv3.Compare(clientv3.Value(presence), "=", string(body)),
			clientv3.Compare(clientv3.LeaseValue(presence), "=", int64(lease)))
	}
	body, _ := json.Marshal(next)
	result, err := store.kv.Txn(probe).If(checks...).Then(clientv3.OpPut(key, string(body))).Commit()
	if err != nil {
		return HostPlacement{}, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != store.clusterID {
		return HostPlacement{}, ErrConsensusIdentity
	}
	if result.Succeeded {
		return next, nil
	}
	replayed, _, err := store.readHostPlacement(ctx, clusterID, node)
	if err == nil && replayed == next {
		return next, nil
	}
	if err == nil && replayed == current {
		return HostPlacement{}, ErrHostPlacementUnconfirmed
	}
	return HostPlacement{}, errors.Join(ErrHostPlacementChanged, err)
}

func (s *OwnershipStore) readHostPlacement(ctx context.Context, clusterID, node string) (HostPlacement, int64, error) {
	key := hostPlacementKey(clusterID, node)
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	result, err := s.kv.Get(probe, key)
	if err != nil {
		return HostPlacement{}, 0, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID {
		return HostPlacement{}, 0, ErrConsensusIdentity
	}
	state, err := decodeHostPlacement(key, result.Kvs)
	return state, recordRevision(result.Kvs), err
}

func decodeHostPlacement(key string, records []*mvccpb.KeyValue) (HostPlacement, error) {
	var state HostPlacement
	if len(records) == 0 {
		return state, nil
	}
	if len(records) != 1 || records[0] == nil || string(records[0].Key) != key || records[0].Lease != 0 ||
		json.Unmarshal(records[0].Value, &state) != nil || !uuidPattern.MatchString(state.Revision) {
		return HostPlacement{}, ErrHostPlacementChanged
	}
	return state, nil
}

func (s *OwnershipStore) allowHostPlacement(ctx context.Context, clusterID, node string) (clientv3.Cmp, error) {
	state, revision, err := s.readHostPlacement(ctx, clusterID, node)
	if err != nil {
		return clientv3.Cmp{}, err
	}
	if state.Paused {
		return clientv3.Cmp{}, ErrHostPlacementPaused
	}
	return clientv3.Compare(clientv3.ModRevision(hostPlacementKey(clusterID, node)), "=", revision), nil
}

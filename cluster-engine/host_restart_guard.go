package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

const plannedHostRestartTTL = 180

var ErrHostRestartGuard = errors.New("quorum did not confirm the planned host restart")

func hostRestartGuardKey(clusterID string, node NodeBoot) string {
	return hostPresenceKey(clusterID, node.NodeID) + "/restart/" + node.BootID
}

func reserveHostRestartGuard(ctx context.Context, client *clientv3.Client, cluster uint64, clusterID string, node NodeBoot, operation string, ttl int64) error {
	if !uuidPattern.MatchString(clusterID) || !node.valid() || !uuidPattern.MatchString(operation) || ttl <= 0 || ttl > plannedHostRestartTTL {
		return ErrHostRestartGuard
	}
	key := hostRestartGuardKey(clusterID, node)
	guarded, err := client.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrHostRestartGuard, err)
	}
	if guarded.Header == nil || guarded.Header.ClusterId != cluster {
		return ErrConsensusIdentity
	}
	if len(guarded.Kvs) != 0 {
		if matchesHostRestartGuard(guarded.Kvs, operation) {
			return nil
		}
		return ErrHostRestartGuard
	}
	presenceKey := hostPresenceKey(clusterID, node.NodeID)
	current, heartbeat, err := readHostPresence(ctx, client.KV, cluster, presenceKey, node.NodeID)
	if err != nil || current != node || heartbeat == clientv3.NoLease {
		return errors.Join(ErrHostRestartGuard, err)
	}
	reservation, err := client.Grant(ctx, ttl)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrHostRestartGuard, err)
	}
	if reservation.ResponseHeader == nil || reservation.ClusterId != cluster || reservation.ID == clientv3.NoLease ||
		reservation.TTL <= 0 || reservation.TTL > ttl {
		return ErrConsensusIdentity
	}
	body, _ := json.Marshal(node)
	result, err := client.Txn(ctx).If(
		clientv3.Compare(clientv3.Version(key), "=", 0),
		clientv3.Compare(clientv3.LeaseValue(presenceKey), "=", int64(heartbeat)),
		clientv3.Compare(clientv3.Value(presenceKey), "=", string(body)),
	).Then(clientv3.OpPut(key, operation, clientv3.WithLease(reservation.ID))).Else(clientv3.OpGet(key)).Commit()
	if err != nil {
		// If quorum committed before the response was lost, let the lease
		// stand. A retry of the same operation can recover it.
		return fmt.Errorf("%w: %w", ErrHostRestartGuard, err)
	}
	if result.Header == nil || result.Header.ClusterId != cluster {
		return ErrConsensusIdentity
	}
	if result.Succeeded {
		return nil
	}
	_, _ = client.Revoke(ctx, reservation.ID)
	if len(result.Responses) == 1 {
		existing := result.Responses[0].GetResponseRange()
		if existing != nil && matchesHostRestartGuard(existing.Kvs, operation) {
			return nil
		}
	}
	return ErrHostRestartGuard
}

func matchesHostRestartGuard(records []*mvccpb.KeyValue, operation string) bool {
	return len(records) == 1 && records[0].Lease != 0 && string(records[0].Value) == operation
}

func cancelHostRestartGuard(ctx context.Context, client clientv3.KV, cluster uint64, clusterID string, node NodeBoot, operation string) error {
	key := hostRestartGuardKey(clusterID, node)
	result, err := client.Txn(ctx).If(clientv3.Compare(clientv3.Value(key), "=", operation)).Then(clientv3.OpDelete(key)).Commit()
	if err != nil {
		return errors.Join(ErrHostRestartGuard, err)
	}
	if result.Header == nil || result.Header.ClusterId != cluster {
		return ErrConsensusIdentity
	}
	return nil
}

func (s *OwnershipStore) hasHostRestartGuard(ctx context.Context, clusterID string, node NodeBoot, revision int64) (bool, error) {
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	key := hostRestartGuardKey(clusterID, node)
	response, err := s.kv.Get(probe, key, clientv3.WithRev(revision))
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if response.Header == nil || response.Header.ClusterId != s.clusterID || len(response.Kvs) > 1 {
		return false, ErrConsensusIdentity
	}
	return len(response.Kvs) == 1 && response.Kvs[0].Lease != 0, nil
}

func noHostRestartGuard(clusterID string, node NodeBoot) clientv3.Cmp {
	return clientv3.Compare(clientv3.LeaseValue(hostRestartGuardKey(clusterID, node)), "=", 0)
}

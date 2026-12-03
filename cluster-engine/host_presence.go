package cluster

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/zap"
)

const (
	hostPresencePrefix = "/bbhyper/v1/liveness/"
	hostPresenceTTL    = 20
	hostPresenceTick   = 6 * time.Second
	hostPresenceProbe  = 4 * time.Second
)

var (
	ErrHostPresenceAuthorization = errors.New("host presence requires the node's scoped quorum identity and active access control")
	ErrHostPresenceConflict      = errors.New("a different or invalid host presence lease is registered for this node")
)

type HostPresence struct {
	ClusterID  string    `json:"clusterId"`
	NodeID     string    `json:"nodeId"`
	Present    bool      `json:"present"`
	BootID     string    `json:"bootId,omitempty"`
	ObservedAt time.Time `json:"observedAt"`
}

func hostPresenceKey(clusterID, nodeID string) string {
	return hostPresencePrefix + clusterID + "/" + nodeID
}

func openHostPresence(ctx context.Context, config OwnershipConnection) (*clientv3.Client, error) {
	client, err := openAuthorizedQuorum(ctx, config, false)
	if errors.Is(err, ErrMembershipAuthorization) {
		return nil, ErrHostPresenceAuthorization
	}
	return client, err
}

func openAuthorizedQuorum(ctx context.Context, config OwnershipConnection, administrator bool) (*clientv3.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	config.logger = zap.NewNop()
	for _, endpoint := range config.Endpoints {
		single := config
		single.Endpoints = []string{endpoint}
		access := confirmQuorumEndpoint(ctx, single)
		switch access.state {
		case QuorumAuthorizationDisabled:
			return nil, ErrMembershipAuthorization
		case QuorumConfirmed:
			if access.admin != administrator {
				return nil, ErrMembershipAuthorization
			}
			return newQuorumClient(single)
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, ErrConsensusUnavailable
}

func publishHostPresence(ctx context.Context, config OwnershipConnection, clusterID string, node NodeBoot, ttl int64, tick time.Duration) error {
	if !uuidPattern.MatchString(clusterID) || !node.valid() || len(config.ClientCert.Certificate) == 0 {
		return ErrHostPresenceAuthorization
	}
	cert, err := x509.ParseCertificate(config.ClientCert.Certificate[0])
	if err != nil || cert.Subject.CommonName != node.NodeID {
		return ErrHostPresenceAuthorization
	}
	client, err := openHostPresence(ctx, config)
	if err != nil {
		return err
	}
	defer client.Close()

	key := hostPresenceKey(clusterID, node.NodeID)
	payload, err := json.Marshal(node)
	if err != nil {
		return err
	}
	probe, stop := context.WithTimeout(ctx, hostPresenceProbe)
	defer stop()
	lease, err := client.Grant(probe, ttl)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if lease.ResponseHeader == nil || lease.ClusterId != config.ClusterID || lease.ID == clientv3.NoLease || lease.TTL <= 0 {
		return ErrConsensusIdentity
	}
	result, err := client.Txn(probe).
		If(clientv3.Compare(clientv3.Version(key), "=", 0)).
		Then(clientv3.OpPut(key, string(payload), clientv3.WithLease(lease.ID))).Commit()
	stop()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != config.ClusterID {
		return ErrConsensusIdentity
	}
	if !result.Succeeded {
		return ErrHostPresenceConflict
	}
	return keepHostPresence(ctx, client, config.ClusterID, key, node, lease.ID, tick)
}

func keepHostPresence(ctx context.Context, client *clientv3.Client, expected uint64, key string, node NodeBoot,
	lease clientv3.LeaseID, interval time.Duration,
) error {
	defer func() {
		if ctx.Err() != nil {
			// A clean stop releases only this session's lease. An interrupted
			// connection leaves it to expire on the quorum.
			stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			_, _ = client.Revoke(stop, lease)
		}
	}()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
			beat, err := client.KeepAliveOnce(probe, lease)
			if err != nil {
				cancel()
				if ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
			}
			if beat.ResponseHeader == nil || beat.ClusterId != expected || beat.ID != lease || beat.TTL <= 0 {
				cancel()
				return ErrConsensusIdentity
			}
			value, active, err := readHostPresence(probe, client, expected, key, node.NodeID)
			cancel()
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
			if value != node || active != lease {
				return ErrHostPresenceConflict
			}
		}
	}
}

func observeHostPresence(ctx context.Context, config OwnershipConnection, clusterID, nodeID string) (HostPresence, error) {
	if !uuidPattern.MatchString(clusterID) || !uuidPattern.MatchString(nodeID) {
		return HostPresence{}, ErrHostPresenceAuthorization
	}
	client, err := openHostPresence(ctx, config)
	if err != nil {
		return HostPresence{}, err
	}
	defer client.Close()
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	node, lease, err := readHostPresence(probe, client, config.ClusterID, hostPresenceKey(clusterID, nodeID), nodeID)
	if err != nil {
		return HostPresence{}, err
	}
	return HostPresence{ClusterID: clusterID, NodeID: nodeID, Present: lease != clientv3.NoLease,
		BootID: node.BootID, ObservedAt: time.Now().UTC()}, nil
}

func readHostPresence(ctx context.Context, client clientv3.KV, expected uint64, key, nodeID string) (NodeBoot, clientv3.LeaseID, error) {
	result, err := client.Get(ctx, key)
	if err != nil {
		return NodeBoot{}, clientv3.NoLease, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != expected {
		return NodeBoot{}, clientv3.NoLease, ErrConsensusIdentity
	}
	return decodeHostPresence(result.Kvs, key, nodeID)
}

func decodeHostPresence(records []*mvccpb.KeyValue, key, nodeID string) (NodeBoot, clientv3.LeaseID, error) {
	if len(records) == 0 {
		return NodeBoot{}, clientv3.NoLease, nil
	}
	entry := records[0]
	var node NodeBoot
	if len(records) != 1 || entry == nil || string(entry.Key) != key || entry.Lease == 0 || len(entry.Value) > 1024 ||
		json.Unmarshal(entry.Value, &node) != nil || !node.valid() || node.NodeID != nodeID {
		return NodeBoot{}, clientv3.NoLease, ErrHostPresenceConflict
	}
	return node, clientv3.LeaseID(entry.Lease), nil
}

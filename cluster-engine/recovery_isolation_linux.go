//go:build linux

package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sys/unix"
)

// AttestHostQuorumIsolation checks every former writer in a root-owned
// independent inventory. Only reads are sent to the fencing controllers.
func AttestHostQuorumIsolation(ctx context.Context, inventoryPath, fencingDir, operation string, inspector NodeBoot) (QuorumIsolationReceipt, error) {
	if os.Geteuid() != 0 || !filepath.IsAbs(inventoryPath) {
		return QuorumIsolationReceipt{}, ErrQuorumRecoveryIsolation
	}
	fd, err := openOwnershipDirectory(filepath.Dir(inventoryPath))
	if err != nil {
		return QuorumIsolationReceipt{}, err
	}
	defer unix.Close(fd)
	raw, err := readOwnershipFile(fd, filepath.Base(inventoryPath), 64<<10)
	if err != nil {
		return QuorumIsolationReceipt{}, err
	}
	var inventory RecoveryWriterInventory
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&inventory); err != nil || decoder.Decode(new(any)) != io.EOF ||
		!uuidPattern.MatchString(inventory.ClusterID) || !inspector.valid() {
		return QuorumIsolationReceipt{}, ErrQuorumRecoveryIsolation
	}
	config, err := hostQuorumManagement(hostQuorumObserverDir, hostQuorumAdminDir, inspector.NodeID, inventory.ClusterID)
	if err != nil {
		return QuorumIsolationReceipt{}, err
	}
	if config.ClusterID != inventory.TargetEtcd || config.ClusterID == inventory.SourceEtcd {
		return QuorumIsolationReceipt{}, ErrConsensusIdentity
	}
	client, err := openRecoveryQuorumAdmin(ctx, config)
	if err != nil {
		return QuorumIsolationReceipt{}, err
	}
	defer client.Close()
	store := newOwnershipStore(client.KV, config.ClusterID)
	return store.attestQuorumIsolation(ctx, inventory, inspector, operation, func(scope context.Context, writers []RecoveryWriter) error {
		return verifyRetiredWriters(scope, fencingDir, inventory.ClusterID, writers)
	})
}

func verifyRetiredWriters(ctx context.Context, directory, clusterID string, writers []RecoveryWriter) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	clients := make([]*redfishClient, 0, len(writers))
	defer func() {
		for _, client := range clients {
			client.client.CloseIdleConnections()
		}
	}()
	for _, writer := range writers {
		if err := ctx.Err(); err != nil {
			return err
		}
		client, err := readRedfishClient(directory, clusterID, writer.NodeID)
		if err != nil {
			return fmt.Errorf("%w: node %s: %w", ErrQuorumRecoveryIsolation, writer.NodeID, err)
		}
		clients = append(clients, client)
		if client.target.SystemUUID != writer.SystemUUID {
			return fmt.Errorf("%w: physical system UUID changed for node %s", ErrQuorumRecoveryIsolation, writer.NodeID)
		}
	}
	for round := 0; round < 2; round++ {
		group, scope := errgroup.WithContext(ctx)
		group.SetLimit(8)
		for index, client := range clients {
			group.Go(func() error {
				system, err := client.readSystem(scope)
				if err != nil {
					return fmt.Errorf("%w: node %s: %w", ErrQuorumRecoveryIsolation, writers[index].NodeID, err)
				}
				if system.PowerState != "Off" {
					return fmt.Errorf("%w: node %s is %s", ErrQuorumRecoveryIsolation, writers[index].NodeID, system.PowerState)
				}
				return nil
			})
		}
		if err := group.Wait(); err != nil {
			return err
		}
		if round == 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	return nil
}

//go:build linux

package cluster

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
	"go.etcd.io/etcd/api/v3/mvccpb"
)

// ReadArchivedQuorumState reads a native etcd snapshot after the platform
// archive and snapshot checksum have been verified. No etcd process or listener
// is started, and no archived credentials are used.
func ReadArchivedQuorumState(ctx context.Context, filename string, rawConfig []byte) (ArchivedQuorumState, error) {
	var config hostOwnershipConfig
	decoder := json.NewDecoder(bytes.NewReader(rawConfig))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil || decoder.Decode(new(any)) != io.EOF ||
		!uuidPattern.MatchString(config.ClusterID) || config.EtcdClusterID == 0 {
		return ArchivedQuorumState{}, ErrQuorumRecoverySnapshot
	}
	db, err := bolt.Open(filename, 0600, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		return ArchivedQuorumState{}, fmt.Errorf("%w: %w", ErrQuorumRecoverySnapshot, err)
	}
	defer db.Close()
	state := ArchivedQuorumState{ClusterID: config.ClusterID, EtcdCluster: config.EtcdClusterID}
	claims := make(map[string]ArchivedQuorumClaim)
	type recoveredEntry struct {
		writer   RecoveryActivation
		revision int64
	}
	writers := make(map[string]recoveredEntry)
	var seal QuorumRecoveryHold
	err = db.View(func(tx *bolt.Tx) error {
		keys := tx.Bucket([]byte("key"))
		if keys == nil {
			return ErrQuorumRecoverySnapshot
		}
		prefix := ownershipPrefix + config.ClusterID + "/"
		return keys.ForEach(func(revision, value []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			var row mvccpb.KeyValue
			if value == nil || row.Unmarshal(value) != nil {
				return ErrQuorumRecoverySnapshot
			}
			id, matched := strings.CutPrefix(string(row.Key), prefix)
			if !matched {
				return nil
			}
			main, tombstone, err := archivedQuorumRevision(revision)
			if err != nil {
				return err
			}
			state.LastRevision = max(state.LastRevision, main)
			if id == clusterRecoverySealName {
				if tombstone {
					seal = QuorumRecoveryHold{}
				} else if row.ModRevision != main || row.Lease != 0 || json.Unmarshal(row.Value, &seal) != nil {
					return ErrQuorumRecoverySnapshot
				}
				return nil
			}
			if vmID, recovered := strings.CutPrefix(id, recoveredWriterPath); recovered {
				if !uuidPattern.MatchString(vmID) {
					return ErrQuorumRecoverySnapshot
				}
				if tombstone {
					delete(writers, vmID)
					return nil
				}
				var writer RecoveryActivation
				if row.ModRevision != main || row.Lease != 0 || json.Unmarshal(row.Value, &writer) != nil {
					return ErrQuorumRecoverySnapshot
				}
				writers[vmID] = recoveredEntry{writer: writer, revision: main}
				return nil
			}
			if !uuidPattern.MatchString(id) {
				return ErrQuorumRecoverySnapshot
			}
			if tombstone {
				delete(claims, id)
				return nil
			}
			vm := VM{ClusterID: config.ClusterID, ID: id}
			if row.ModRevision != main || row.Lease != 0 {
				return ErrQuorumRecoverySnapshot
			}
			claim, err := readArchivedSnapshotClaim(vm, row.Value)
			if err != nil {
				return err
			}
			claim.Revision = main
			claims[id] = claim
			return nil
		})
	})
	if err != nil {
		return ArchivedQuorumState{}, err
	}
	for id, release := range writers {
		writer := release.writer
		old, found := claims[id]
		vm := VM{ClusterID: config.ClusterID, ID: id}
		if !found || !recoveredSealValid(seal, vm.ClusterID, config.EtcdClusterID) ||
			!writer.valid(vm, seal) || writer.Previous != old.Ownership.Claim || release.revision <= old.Revision {
			return ArchivedQuorumState{}, ErrQuorumRecoverySnapshot
		}
		// In the next disaster this writer is the historical owner, and
		// its prior owner remains part of the old-writer evidence.
		activation := writer.request()
		move := Handoff{ID: activation.ReceiptID, Previous: activation.Previous, Destination: writer.Claim.Owner}
		evidence := "quorum-recovery:" + activation.ReceiptID
		if writer.LastRestart != (RecoveryRestart{}) {
			move = Handoff{ID: writer.LastRestart.ID, Previous: writer.LastRestart.From, Destination: writer.Claim.Owner}
			evidence = "quorum-restart:" + writer.LastRestart.IsolationReceipt
		}
		prior := append((clusterRecoveryRecord{Claim: old}).physicalWriters(), writer.RetiredWriters...)
		slices.Sort(prior)
		claim := ArchivedQuorumClaim{Revision: release.revision, Ownership: Ownership{Claim: writer.Claim,
			Fenced: &FenceProof{Handoff: move, Evidence: evidence}}, PriorWriters: slices.Compact(prior)}
		if !claim.valid(vm) {
			return ArchivedQuorumState{}, ErrQuorumRecoverySnapshot
		}
		claims[id] = claim
	}
	state.Claims = make([]ArchivedQuorumClaim, 0, len(claims))
	for _, claim := range claims {
		state.Claims = append(state.Claims, claim)
	}
	slices.SortFunc(state.Claims, func(a, b ArchivedQuorumClaim) int {
		return strings.Compare(a.Ownership.Claim.VM.ID, b.Ownership.Claim.VM.ID)
	})
	return state, nil
}

// etcd 3.5 and 3.6 both order updates by a big-endian revision pair. A
// suffixed tombstone removes the preceding value for the same application key.
func archivedQuorumRevision(key []byte) (int64, bool, error) {
	if (len(key) != 17 && len(key) != 18) || key[8] != '_' || (len(key) == 18 && key[17] != 't') {
		return 0, false, ErrQuorumRecoverySnapshot
	}
	main := binary.BigEndian.Uint64(key[:8])
	sub := binary.BigEndian.Uint64(key[9:17])
	if main == 0 || main > math.MaxInt64 || sub > math.MaxInt64 {
		return 0, false, ErrQuorumRecoverySnapshot
	}
	return int64(main), len(key) == 18, nil
}

func readArchivedSnapshotClaim(vm VM, value []byte) (ArchivedQuorumClaim, error) {
	if len(value) <= 16<<10 {
		var archived clusterRecoveryRecord
		if json.Unmarshal(value, &archived) == nil && archived.Version == 1 &&
			archived.Claim.valid(vm) {
			return archived.Claim, nil
		}
	}
	var current Ownership
	if len(value) > 4096 || json.Unmarshal(value, &current) != nil || !current.valid(vm) {
		return ArchivedQuorumClaim{}, ErrQuorumRecoverySnapshot
	}
	return ArchivedQuorumClaim{Ownership: current}, nil
}

package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

const haEventPrefix = "/bbhyper/v1/ha-events/"
const haEventPageSize = 32

type HAFailoverEvent struct {
	Handoff     Handoff       `json:"handoff"`
	ConfirmedAt time.Time     `json:"confirmedAt"`
	GuestCheck  *HAGuestCheck `json:"guestCheck,omitempty"`
}

type HAEventCursor struct {
	ClusterID string `json:"clusterId,omitempty"`
	QuorumID  string `json:"quorumId,omitempty"`
	Revision  int64  `json:"revision,omitempty"`
}

type HAEventEntry struct {
	Revision int64           `json:"revision"`
	Event    HAFailoverEvent `json:"event"`
}

type HAEventPage struct {
	Next    HAEventCursor  `json:"next"`
	Entries []HAEventEntry `json:"entries"`
}

func (event HAFailoverEvent) Valid() bool {
	return event.Handoff.valid() && event.Handoff.HAApproval != "" &&
		!event.ConfirmedAt.IsZero() && event.ConfirmedAt.Year() >= 1 && event.ConfirmedAt.Year() < 10000 &&
		(event.GuestCheck == nil || event.GuestCheck.valid(event.ConfirmedAt))
}

func (event HAFailoverEvent) key() string {
	move := event.Handoff
	vm := move.Previous.VM
	return fmt.Sprintf("%s%s/%s/%s/%020d-%s", haEventPrefix, vm.ClusterID, move.Destination.NodeID,
		vm.ID, move.nextClaim().Generation, move.ID)
}

func (cursor HAEventCursor) Valid() bool {
	if cursor == (HAEventCursor{}) {
		return true
	}
	id, err := strconv.ParseUint(cursor.QuorumID, 16, 64)
	return err == nil && id != 0 && cursor.QuorumID == fmt.Sprintf("%016x", id) &&
		uuidPattern.MatchString(cursor.ClusterID) && cursor.Revision > 0 && cursor.Revision < math.MaxInt64
}

func (cursor HAEventCursor) SameQuorum(other HAEventCursor) bool {
	return cursor.ClusterID == other.ClusterID && cursor.QuorumID == other.QuorumID
}

func (page HAEventPage) Valid(destination string, after HAEventCursor) bool {
	if !uuidPattern.MatchString(destination) || page.Next == (HAEventCursor{}) || !page.Next.Valid() ||
		page.Entries == nil || len(page.Entries) > haEventPageSize || !after.Valid() {
		return false
	}
	previous := int64(0)
	if page.Next.SameQuorum(after) {
		previous = after.Revision
	}
	for _, entry := range page.Entries {
		if !entry.Event.Valid() || entry.Event.Handoff.Previous.VM.ClusterID != page.Next.ClusterID ||
			entry.Event.Handoff.Destination.NodeID != destination || entry.Revision <= previous {
			return false
		}
		previous = entry.Revision
	}
	if len(page.Entries) != 0 {
		return page.Next.Revision == previous
	}
	return page.Next.Revision >= previous
}

// Every start confirmation creates one immutable journal key in its own
// transaction. Sort by mod revision so a cursor cannot skip any retained event.
func (s *OwnershipStore) readHAEventPage(ctx context.Context, clusterID, node string, after HAEventCursor) (HAEventPage, error) {
	if !uuidPattern.MatchString(clusterID) || !uuidPattern.MatchString(node) || !after.Valid() {
		return HAEventPage{}, ErrHAProtectionInvalid
	}
	next := HAEventCursor{ClusterID: clusterID, QuorumID: fmt.Sprintf("%016x", s.clusterID)}
	minimum := int64(1)
	if next.SameQuorum(after) {
		minimum = after.Revision + 1
	}
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	prefix := haEventPrefix + clusterID + "/" + node + "/"
	result, err := s.kv.Get(probe, prefix, clientv3.WithPrefix(), clientv3.WithMinModRev(minimum),
		clientv3.WithSort(clientv3.SortByModRevision, clientv3.SortAscend), clientv3.WithLimit(haEventPageSize))
	if err != nil {
		return HAEventPage{}, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if result.Header == nil || result.Header.ClusterId != s.clusterID || result.Header.Revision < minimum-1 ||
		len(result.Kvs) > haEventPageSize || (result.More && len(result.Kvs) == 0) {
		return HAEventPage{}, ErrConsensusIdentity
	}
	page := HAEventPage{Next: next, Entries: make([]HAEventEntry, 0, len(result.Kvs))}
	page.Next.Revision = result.Header.Revision
	for _, kv := range result.Kvs {
		var event HAFailoverEvent
		if kv == nil || kv.ModRevision < minimum || kv.ModRevision > result.Header.Revision || kv.Lease != 0 || kv.Version != 1 ||
			len(kv.Value) > 2048 || json.Unmarshal(kv.Value, &event) != nil || string(kv.Key) != event.key() {
			return HAEventPage{}, ErrHAProtectionConflict
		}
		page.Entries = append(page.Entries, HAEventEntry{Revision: kv.ModRevision, Event: event})
		page.Next.Revision = kv.ModRevision
	}
	if !page.Valid(node, after) {
		return HAEventPage{}, ErrHAProtectionConflict
	}
	return page, nil
}

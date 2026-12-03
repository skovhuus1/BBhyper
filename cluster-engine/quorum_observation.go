package cluster

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/zap"
)

const (
	QuorumUnconfigured          = "unconfigured"
	QuorumConfigurationError    = "configuration_error"
	QuorumUnavailable           = "unavailable"
	QuorumAuthorizationDisabled = "authorization_disabled"
	QuorumConfirmed             = "confirmed"
)

type QuorumObservedMember struct {
	ID               string `json:"id"`
	Name             string `json:"name,omitempty"`
	Learner          bool   `json:"learner"`
	ContactConfirmed bool   `json:"contactConfirmed"`
}

// QuorumObservation is safe to send over the inventory plane. The authoritative
// membership and direct contact signals are deliberately independent.
type QuorumObservation struct {
	State         string                 `json:"state"`
	ObservedAt    time.Time              `json:"observedAt"`
	ClusterID     string                 `json:"clusterId,omitempty"`
	LeaderID      string                 `json:"leaderId,omitempty"`
	Voters        int                    `json:"voters,omitempty"`
	VotesRequired int                    `json:"votesRequired,omitempty"`
	Members       []QuorumObservedMember `json:"members,omitempty"`
	Manageable    bool                   `json:"manageable,omitempty"`
}

func (o QuorumObservation) Valid() bool {
	if o.ObservedAt.IsZero() || (o.Manageable && o.State != QuorumConfirmed) {
		return false
	}
	switch o.State {
	case QuorumUnconfigured, QuorumConfigurationError:
		return o.ClusterID == "" && len(o.Members) == 0 && o.LeaderID == "" && o.Voters == 0 && o.VotesRequired == 0
	case QuorumUnavailable, QuorumAuthorizationDisabled:
		return uuidPattern.MatchString(o.ClusterID) && len(o.Members) == 0 && o.LeaderID == "" && o.Voters == 0 && o.VotesRequired == 0
	case QuorumConfirmed:
		if !uuidPattern.MatchString(o.ClusterID) || len(o.Members) == 0 || len(o.Members) > 256 {
			return false
		}
	default:
		return false
	}
	ids := make(map[string]bool, len(o.Members))
	voters := 0
	leaderFound := o.LeaderID == ""
	for _, member := range o.Members {
		if _, valid := membershipID(member.ID); !valid || ids[member.ID] ||
			(member.Name != "" && !quorumPeerName.MatchString(member.Name)) {
			return false
		}
		ids[member.ID] = true
		if !member.Learner {
			voters++
			leaderFound = leaderFound || (member.ID == o.LeaderID && member.ContactConfirmed)
		}
	}
	return leaderFound && voters > 0 && o.Voters == voters && o.VotesRequired == voters/2+1
}

func observeOwnershipQuorum(ctx context.Context, clusterID string, config OwnershipConnection) QuorumObservation {
	result := QuorumObservation{State: QuorumUnavailable, ClusterID: clusterID}
	// A refused administrator-only probe is expected with observer rights.
	// The panel reports failures without logging each periodic probe.
	config.logger = zap.NewNop()
	client, err := newQuorumClient(config)
	if err != nil {
		result.ObservedAt = time.Now().UTC()
		return result
	}
	defer client.Close()
	readOwnershipQuorum(ctx, client, config, &result)
	result.ObservedAt = time.Now().UTC()
	return result
}

func readOwnershipQuorum(ctx context.Context, client *clientv3.Client, config OwnershipConnection, result *QuorumObservation) {
	authority := &MembershipController{client: client, clusterID: config.ClusterID}
	access := confirmQuorumRead(ctx, config)
	if access.state != QuorumConfirmed {
		result.State = access.state
		return
	}
	members, err := authority.members(ctx)
	if err != nil || len(members) > 256 {
		return
	}

	contacts, latestTerm := observeQuorumContacts(ctx, client, config, access.term)
	result.Members = make([]QuorumObservedMember, 0, len(members))
	leaders := 0
	for _, member := range members {
		name := member.Name
		if !quorumPeerName.MatchString(name) {
			name = ""
		}
		contact, reached := contacts[member.ID]
		result.Members = append(result.Members, QuorumObservedMember{
			ID: member.ID, Name: name, Learner: member.Learner, ContactConfirmed: reached,
		})
		if !member.Learner && contact.leader && contact.term == latestTerm {
			leaders++
			result.LeaderID = member.ID
		}
	}
	if leaders != 1 {
		result.LeaderID = ""
	}
	result.Voters = countVoters(members)
	result.VotesRequired = result.Voters/2 + 1
	result.State = QuorumConfirmed
}

type quorumRead struct {
	state string
	term  uint64
	admin bool
}

func confirmQuorumRead(ctx context.Context, config OwnershipConnection) quorumRead {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	replies := make(chan quorumRead, len(config.Endpoints))
	slots := make(chan struct{}, 8)
	for _, endpoint := range config.Endpoints {
		go func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				replies <- quorumRead{state: QuorumUnavailable}
				return
			}
			single := config
			single.Endpoints = []string{endpoint}
			replies <- confirmQuorumEndpoint(ctx, single)
		}()
	}
	result := quorumRead{state: QuorumUnavailable}
	for range config.Endpoints {
		probe := <-replies
		if probe.state == QuorumConfirmed {
			return probe
		}
		if probe.state == QuorumAuthorizationDisabled {
			result = probe
		}
	}
	return result
}

func confirmQuorumEndpoint(ctx context.Context, config OwnershipConnection) quorumRead {
	unavailable := quorumRead{state: QuorumUnavailable}
	client, err := newQuorumClient(config)
	if err != nil {
		return unavailable
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer cancel()
	identity := &MembershipController{clusterID: config.ClusterID}
	// A count-only linearizable read verifies quorum and the permission the
	// enrolled client already uses without retrieving VM values.
	read, err := client.Get(ctx, ownershipPrefix, clientv3.WithCountOnly())
	if err != nil || identity.verifyHeader(read.Header) != nil {
		return unavailable
	}
	authorization, err := client.AuthStatus(ctx)
	// With auth enabled, etcd reserves AuthStatus for its administrators.
	// The authenticated read and access check share this pinned endpoint.
	if errors.Is(err, rpctypes.ErrPermissionDenied) {
		return quorumRead{state: QuorumConfirmed, term: read.Header.RaftTerm}
	}
	if err != nil || identity.verifyHeader(authorization.Header) != nil {
		return unavailable
	}
	if !authorization.Enabled {
		return quorumRead{state: QuorumAuthorizationDisabled}
	}
	return quorumRead{state: QuorumConfirmed, term: read.Header.RaftTerm, admin: true}
}

type quorumContact struct {
	member string
	term   uint64
	leader bool
}

func observeQuorumContacts(ctx context.Context, client *clientv3.Client, config OwnershipConnection, minimumTerm uint64) (map[string]quorumContact, uint64) {
	// Only probe trusted, locally enrolled destinations, never URLs learned
	// from a membership response.
	endpoints := config.Endpoints
	replies := make(chan quorumContact, len(endpoints))
	slots := make(chan struct{}, 8)
	for _, endpoint := range endpoints {
		go func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				replies <- quorumContact{}
				return
			}
			probe, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			defer cancel()
			status, err := client.Status(probe, endpoint)
			var contact quorumContact
			if err == nil && status.Header != nil && status.Header.ClusterId == config.ClusterID &&
				status.Header.MemberId != 0 && status.RaftTerm >= minimumTerm {
				contact.member = fmt.Sprintf("%016x", status.Header.MemberId)
				contact.term = status.RaftTerm
				contact.leader = status.Leader == status.Header.MemberId && !status.IsLearner
			}
			replies <- contact
		}()
	}
	contacts := make(map[string]quorumContact)
	latestTerm := minimumTerm
	for range endpoints {
		contact := <-replies
		if previous := contacts[contact.member]; contact.member != "" && contact.term >= previous.term {
			if contact.term == previous.term && (!previous.leader || !contact.leader) {
				contact.leader = false
			}
			contacts[contact.member] = contact
			latestTerm = max(latestTerm, contact.term)
		}
	}
	return contacts, latestTerm
}

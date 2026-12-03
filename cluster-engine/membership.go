package cluster

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

var (
	ErrMembershipConflict      = errors.New("the requested quorum member or operation conflicts with current state")
	ErrMembershipPending       = errors.New("a quorum membership change is pending")
	ErrMembershipUnsafe        = errors.New("removing this voter would leave fewer than three voting members")
	ErrMemberNotReady          = errors.New("the quorum learner has not caught up")
	ErrMembershipAuthorization = errors.New("quorum membership requires etcd authorization")
	ErrMembershipLeader        = errors.New("none of the available quorum endpoints is the active leader")
	ErrHostMembershipDisabled  = errors.New("quorum membership administration is unavailable on this host")
)

const (
	AddLearner     = "add-learner"
	PromoteLearner = "promote-learner"
	RemoveMember   = "remove"
)

type QuorumMember struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	PeerURLs   []string `json:"peerUrls"`
	ClientURLs []string `json:"clientUrls"`
	Learner    bool     `json:"learner"`
}

type MembershipSnapshot struct {
	Members       []QuorumMember    `json:"members"`
	LeaderID      string            `json:"leaderId,omitempty"`
	Voters        int               `json:"voters"`
	VotesRequired int               `json:"votesRequired"`
	Pending       *MembershipAction `json:"pending,omitempty"`
}

type MembershipAction struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	PeerURL  string `json:"peerUrl,omitempty"`
	MemberID string `json:"memberId,omitempty"`
}

type MembershipReceipt struct {
	Action   MembershipAction `json:"action"`
	MemberID string           `json:"memberId"`
}

type MembershipRequest struct {
	ClusterID string `json:"clusterId"`
	MembershipAction
}

func (r MembershipRequest) Valid() bool {
	return uuidPattern.MatchString(r.ClusterID) && r.MembershipAction.valid()
}

func (r MembershipReceipt) ValidFor(action MembershipAction) bool {
	_, valid := membershipID(r.MemberID)
	return valid && r.Action == action && (action.Kind == AddLearner || r.MemberID == action.MemberID)
}

type MembershipController struct {
	client    *clientv3.Client
	endpoint  string
	clusterID uint64
	prefix    string
}

// OpenMembershipController binds the operation to the verified Raft leader. It
// must use the cluster administrator's private credentials.
func OpenMembershipController(ctx context.Context, clusterID string, config OwnershipConnection) (*MembershipController, func() error, error) {
	if !uuidPattern.MatchString(clusterID) || len(config.Endpoints) == 0 {
		return nil, nil, ErrMembershipConflict
	}
	var last error
	for _, endpoint := range config.Endpoints {
		single := config
		single.Endpoints = []string{endpoint}
		client, err := newQuorumClient(single)
		if err != nil {
			return nil, nil, err
		}
		control := &MembershipController{
			client: client, endpoint: endpoint, clusterID: config.ClusterID,
			prefix: fmt.Sprintf("/bbhyper/v1/membership/%016x/", config.ClusterID),
		}
		err = control.verifyLeader(ctx)
		if err == nil {
			_, err = control.members(ctx)
		}
		if err == nil {
			err = control.verifyAuthorization(ctx)
		}
		if err == nil {
			return control, client.Close, nil
		}
		_ = client.Close()
		if errors.Is(err, ErrConsensusIdentity) || errors.Is(err, ErrMembershipConflict) ||
			errors.Is(err, ErrMembershipAuthorization) || ctx.Err() != nil {
			return nil, nil, err
		}
		last = err
	}
	return nil, nil, last
}

func (c *MembershipController) status(ctx context.Context) (*clientv3.StatusResponse, error) {
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	status, err := c.client.Status(probe, c.endpoint)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if err := c.verifyHeader(status.Header); err != nil {
		return nil, err
	}
	return status, nil
}

func (c *MembershipController) verifyLeader(ctx context.Context) error {
	status, err := c.status(ctx)
	if err != nil {
		return err
	}
	if status.Leader == 0 || status.Leader != status.Header.MemberId || status.IsLearner {
		return ErrMembershipLeader
	}
	return nil
}

func (c *MembershipController) verifyAuthorization(ctx context.Context) error {
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	status, err := c.client.AuthStatus(probe)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrMembershipAuthorization, err)
	}
	if err := c.verifyHeader(status.Header); err != nil {
		return err
	}
	if !status.Enabled {
		return ErrMembershipAuthorization
	}
	return nil
}

func (c *MembershipController) Snapshot(ctx context.Context) (MembershipSnapshot, error) {
	members, err := c.members(ctx)
	if err != nil {
		return MembershipSnapshot{}, err
	}
	pending, _, err := c.readPending(ctx)
	if err != nil {
		return MembershipSnapshot{}, err
	}
	status, err := c.status(ctx)
	if err != nil {
		return MembershipSnapshot{}, err
	}
	voters := countVoters(members)
	result := MembershipSnapshot{Members: members, Voters: voters, VotesRequired: voters/2 + 1, Pending: pending}
	if status.Leader != 0 {
		result.LeaderID = fmt.Sprintf("%016x", status.Leader)
	}
	return result, nil
}

func (c *MembershipController) members(ctx context.Context) ([]QuorumMember, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	response, err := c.client.MemberList(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if err := c.verifyHeader(response.Header); err != nil {
		return nil, err
	}
	out := make([]QuorumMember, 0, len(response.Members))
	ids := make(map[string]bool)
	addresses := make(map[string]bool)
	for _, member := range response.Members {
		if member == nil || member.ID == 0 || len(member.PeerURLs) == 0 {
			return nil, ErrMembershipConflict
		}
		id := fmt.Sprintf("%016x", member.ID)
		if ids[id] {
			return nil, ErrMembershipConflict
		}
		ids[id] = true
		peers := make([]string, 0, len(member.PeerURLs))
		for _, raw := range member.PeerURLs {
			peer := normalizedPeerURL(raw)
			if peer == "" || addresses[peer] {
				return nil, ErrMembershipConflict
			}
			addresses[peer] = true
			peers = append(peers, peer)
		}
		out = append(out, QuorumMember{ID: id, Name: member.Name, PeerURLs: peers, ClientURLs: member.ClientURLs, Learner: member.IsLearner})
	}
	if countVoters(out) == 0 {
		return nil, ErrMembershipConflict
	}
	slices.SortFunc(out, func(a, b QuorumMember) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (c *MembershipController) verifyHeader(header *etcdserverpb.ResponseHeader) error {
	if header == nil || header.ClusterId != c.clusterID {
		return ErrConsensusIdentity
	}
	return nil
}

func (a MembershipAction) valid() bool {
	if !uuidPattern.MatchString(a.ID) {
		return false
	}
	switch a.Kind {
	case AddLearner:
		return a.MemberID == "" && a.PeerURL != "" && a.PeerURL == normalizedPeerURL(a.PeerURL)
	case PromoteLearner, RemoveMember:
		_, valid := membershipID(a.MemberID)
		return a.PeerURL == "" && valid
	default:
		return false
	}
}

func membershipID(value string) (uint64, bool) {
	id, err := strconv.ParseUint(value, 16, 64)
	return id, err == nil && id != 0 && value == fmt.Sprintf("%016x", id)
}

func countVoters(members []QuorumMember) int {
	voters := 0
	for _, member := range members {
		if !member.Learner {
			voters++
		}
	}
	return voters
}

func normalizedPeerURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 512 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") {
		return ""
	}
	host, port, err := net.SplitHostPort(u.Host)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || number == 0 || strings.ContainsRune(host, '%') {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsUnspecified() || ip.IsMulticast()) {
		return ""
	}
	return "https://" + net.JoinHostPort(strings.ToLower(host), strconv.FormatUint(number, 10))
}

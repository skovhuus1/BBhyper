package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

const (
	liveMigrationPeerLimit     = 64
	liveMigrationPeerRetention = 15 * time.Minute
	LiveMigrationPeerWaiting   = "waiting"
	LiveMigrationPeerAttached  = "attached"
	LiveMigrationPeerFailed    = "failed"
	LiveMigrationPeerClosed    = "closed"
)

type LiveMigrationPeerConnection struct {
	Plan  compute.LiveMigrationPeerPlan  `json:"plan"`
	Offer compute.LiveMigrationPeerOffer `json:"offer"`
}

type LiveMigrationPeerStatus struct {
	Local      compute.LiveMigrationVMRequest `json:"local"`
	Receiving  bool                           `json:"receiving"`
	PlanSHA256 string                         `json:"planSha256"`
	State      string                         `json:"state"`
}

func (status LiveMigrationPeerStatus) ValidFor(plan compute.LiveMigrationPeerPlan) bool {
	if status.Local != plan.Stream.Local || status.Receiving != plan.Stream.Receiving || status.PlanSHA256 != migrationPeerPlanHash(plan) {
		return false
	}
	switch status.State {
	case LiveMigrationPeerWaiting, LiveMigrationPeerAttached, LiveMigrationPeerFailed, LiveMigrationPeerClosed:
		return true
	default:
		return false
	}
}

func migrationPeerHash(value any) [sha256.Size]byte {
	encoded, _ := json.Marshal(value)
	return sha256.Sum256(encoded)
}

func migrationPeerPlanHash(plan compute.LiveMigrationPeerPlan) string {
	digest := migrationPeerHash(plan)
	return hex.EncodeToString(digest[:])
}

type liveMigrationReceiver interface {
	Offer() compute.LiveMigrationPeerOffer
	Attach(context.Context) error
	Close() error
}

type liveMigrationPeerSession struct {
	status    LiveMigrationPeerStatus
	operation [sha256.Size]byte
	offer     compute.LiveMigrationPeerOffer
	setup     chan struct{}
	setupErr  error
	finished  time.Time
	cancel    context.CancelFunc
}

// LiveMigrationPeerOperations tracks the direct connection independently of
// individual controller requests. Once QEMU owns the stream the agent has no
// data connection to keep open.
type LiveMigrationPeerOperations struct {
	ctx         context.Context
	listen      func(context.Context, compute.LiveMigrationPeerPlan) (liveMigrationReceiver, error)
	connect     func(context.Context, compute.LiveMigrationPeerPlan, compute.LiveMigrationPeerOffer) error
	probeSlots  chan struct{}
	listenProbe func(context.Context, compute.LiveMigrationNetworkCheck) (migrationNetworkProbe, error)
	checkProbe  func(context.Context, compute.LiveMigrationNetworkCheck, compute.LiveMigrationPeerOffer) error
	mu          sync.Mutex
	active      map[string]*liveMigrationPeerSession
}

func NewLiveMigrationPeerOperations(ctx context.Context) *LiveMigrationPeerOperations {
	return &LiveMigrationPeerOperations{
		ctx: ctx, active: make(map[string]*liveMigrationPeerSession), connect: compute.ConnectLiveMigrationPeer,
		probeSlots: make(chan struct{}, 8), checkProbe: compute.CheckLiveMigrationNetwork,
		listenProbe: func(ctx context.Context, check compute.LiveMigrationNetworkCheck) (migrationNetworkProbe, error) {
			return compute.ListenLiveMigrationNetwork(ctx, check)
		},
		listen: func(ctx context.Context, plan compute.LiveMigrationPeerPlan) (liveMigrationReceiver, error) {
			return compute.ListenLiveMigrationPeer(ctx, plan)
		},
	}
}

func (peers *LiveMigrationPeerOperations) reserve(plan compute.LiveMigrationPeerPlan, operation [sha256.Size]byte,
	run func(context.Context, *liveMigrationPeerSession),
) (*liveMigrationPeerSession, error) {
	peers.mu.Lock()
	defer peers.mu.Unlock()
	if err := peers.ctx.Err(); err != nil {
		return nil, err
	}
	id := plan.Stream.Local.Handoff.ID
	now := time.Now()
	var oldest string
	for key, candidate := range peers.active {
		if candidate.finished.IsZero() {
			continue
		}
		if now.Sub(candidate.finished) >= liveMigrationPeerRetention {
			delete(peers.active, key)
		} else if oldest == "" || candidate.finished.Before(peers.active[oldest].finished) {
			oldest = key
		}
	}
	if existing, found := peers.active[id]; found {
		if existing.operation != operation {
			return nil, cluster.ErrOwnershipConflict
		}
		return existing, nil
	}
	if len(peers.active) >= liveMigrationPeerLimit {
		if oldest == "" {
			return nil, VMError{"host_busy"}
		}
		delete(peers.active, oldest)
	}
	ctx, cancel := context.WithCancel(peers.ctx)
	session := &liveMigrationPeerSession{operation: operation, setup: make(chan struct{}), cancel: cancel,
		status: LiveMigrationPeerStatus{Local: plan.Stream.Local, Receiving: plan.Stream.Receiving,
			PlanSHA256: migrationPeerPlanHash(plan), State: LiveMigrationPeerWaiting}}
	peers.active[id] = session
	go func() {
		defer cancel()
		run(ctx, session)
	}()
	return session, nil
}

func (peers *LiveMigrationPeerOperations) offer(ctx context.Context, plan compute.LiveMigrationPeerPlan) (compute.LiveMigrationPeerOffer, error) {
	session, err := peers.reserve(plan, migrationPeerHash(plan), func(ctx context.Context, session *liveMigrationPeerSession) {
		setup, cancel := context.WithTimeout(ctx, 15*time.Second)
		receiver, err := peers.listen(setup, plan)
		cancel()
		if err != nil {
			peers.mu.Lock()
			session.setupErr = err
			if session.status.State == LiveMigrationPeerWaiting {
				delete(peers.active, plan.Stream.Local.Handoff.ID)
			}
			close(session.setup)
			peers.mu.Unlock()
			return
		}
		defer receiver.Close()
		peers.mu.Lock()
		waiting := session.status.State == LiveMigrationPeerWaiting
		if waiting {
			session.offer = receiver.Offer()
		}
		close(session.setup)
		peers.mu.Unlock()
		if waiting {
			peers.finish(session, receiver.Attach(ctx))
		}
	})
	if err != nil {
		return compute.LiveMigrationPeerOffer{}, err
	}
	select {
	case <-ctx.Done():
		return compute.LiveMigrationPeerOffer{}, ctx.Err()
	case <-session.setup:
		peers.mu.Lock()
		defer peers.mu.Unlock()
		if session.status.State == LiveMigrationPeerClosed {
			return compute.LiveMigrationPeerOffer{}, VMError{"live_migration_peer_closed"}
		}
		if session.setupErr != nil {
			return compute.LiveMigrationPeerOffer{}, session.setupErr
		}
		if session.status.State == LiveMigrationPeerFailed {
			return compute.LiveMigrationPeerOffer{}, VMError{"live_migration_peer_failed"}
		}
		return session.offer, nil
	}
}

func (peers *LiveMigrationPeerOperations) start(_ context.Context, input LiveMigrationPeerConnection) (LiveMigrationPeerStatus, error) {
	session, err := peers.reserve(input.Plan, migrationPeerHash(input), func(ctx context.Context, session *liveMigrationPeerSession) {
		connection, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		peers.finish(session, peers.connect(connection, input.Plan, input.Offer))
	})
	if err != nil {
		return LiveMigrationPeerStatus{}, err
	}
	peers.mu.Lock()
	defer peers.mu.Unlock()
	return session.status, nil
}

func (peers *LiveMigrationPeerOperations) finish(session *liveMigrationPeerSession, err error) {
	peers.mu.Lock()
	defer peers.mu.Unlock()
	if session.status.State == LiveMigrationPeerWaiting {
		session.status.State = LiveMigrationPeerAttached
		if err != nil {
			session.status.State = LiveMigrationPeerFailed
			session.offer = compute.LiveMigrationPeerOffer{}
		}
		session.finished = time.Now()
	}
}

func (peers *LiveMigrationPeerOperations) status(_ context.Context, plan compute.LiveMigrationPeerPlan) (LiveMigrationPeerStatus, error) {
	peers.mu.Lock()
	defer peers.mu.Unlock()
	session, found := peers.active[plan.Stream.Local.Handoff.ID]
	if !found || !session.finished.IsZero() && time.Since(session.finished) >= liveMigrationPeerRetention {
		return LiveMigrationPeerStatus{}, VMError{"live_migration_peer_unknown"}
	}
	if !session.status.ValidFor(plan) {
		return LiveMigrationPeerStatus{}, cluster.ErrOwnershipConflict
	}
	return session.status, nil
}

func (peers *LiveMigrationPeerOperations) retire(move cluster.Handoff, receiving bool) {
	if peers == nil {
		return
	}
	peers.mu.Lock()
	defer peers.mu.Unlock()
	session, found := peers.active[move.ID]
	if found && session.status.Local.Handoff == move && session.status.Receiving == receiving {
		session.status.State = LiveMigrationPeerClosed
		session.offer = compute.LiveMigrationPeerOffer{}
		session.finished = time.Now()
		session.cancel()
	}
}

func migrationPeerPlan(receiving bool) func(compute.LiveMigrationPeerPlan) (cluster.Handoff, bool) {
	return func(plan compute.LiveMigrationPeerPlan) (cluster.Handoff, bool) {
		return plan.Stream.Local.Handoff, plan.Valid() && plan.Stream.Receiving == receiving
	}
}

func migrationPeerStatusStep(path string, receiving bool) migrationStep[compute.LiveMigrationPeerPlan, LiveMigrationPeerStatus] {
	return migrationStep[compute.LiveMigrationPeerPlan, LiveMigrationPeerStatus]{
		path: path, destination: receiving, identify: migrationPeerPlan(receiving),
		confirm: func(plan compute.LiveMigrationPeerPlan, status LiveMigrationPeerStatus) bool {
			return status.ValidFor(plan)
		},
	}
}

var (
	migrationPeerOfferStep = migrationStep[compute.LiveMigrationPeerPlan, compute.LiveMigrationPeerOffer]{
		path: "peer-offer", destination: true, identify: migrationPeerPlan(true),
		confirm: func(plan compute.LiveMigrationPeerPlan, offer compute.LiveMigrationPeerOffer) bool {
			return offer.ValidFor(plan)
		},
	}
	migrationPeerConnectStep = migrationStep[LiveMigrationPeerConnection, LiveMigrationPeerStatus]{
		path: "peer-connect",
		identify: func(input LiveMigrationPeerConnection) (cluster.Handoff, bool) {
			return input.Plan.Stream.Local.Handoff, !input.Plan.Stream.Receiving && input.Offer.ValidFor(input.Plan)
		},
		confirm: func(input LiveMigrationPeerConnection, status LiveMigrationPeerStatus) bool {
			return status.ValidFor(input.Plan)
		},
	}
	migrationSourcePeerStatus      = migrationPeerStatusStep("source-peer-status", false)
	migrationDestinationPeerStatus = migrationPeerStatusStep("destination-peer-status", true)
)

func (peers *LiveMigrationPeerOperations) register(mux *http.ServeMux, agentID string) {
	const limit = 32 << 10
	slots := make(chan struct{}, 4)
	migrationPeerOfferStep.register(mux, agentID, slots, limit, peers.offer)
	migrationPeerConnectStep.register(mux, agentID, slots, limit, peers.start)
	migrationSourcePeerStatus.register(mux, agentID, slots, limit, peers.status)
	migrationDestinationPeerStatus.register(mux, agentID, slots, limit, peers.status)
}

func (c *Client) OfferLiveMigrationPeer(ctx context.Context, agentID string, plan compute.LiveMigrationPeerPlan) (compute.LiveMigrationPeerOffer, error) {
	return migrationPeerOfferStep.send(ctx, c, agentID, plan)
}

func (c *Client) ConnectLiveMigrationPeer(ctx context.Context, agentID string, input LiveMigrationPeerConnection) (LiveMigrationPeerStatus, error) {
	return migrationPeerConnectStep.send(ctx, c, agentID, input)
}

func (c *Client) LiveMigrationPeerStatus(ctx context.Context, agentID string, plan compute.LiveMigrationPeerPlan) (LiveMigrationPeerStatus, error) {
	if plan.Stream.Receiving {
		return migrationDestinationPeerStatus.send(ctx, c, agentID, plan)
	}
	return migrationSourcePeerStatus.send(ctx, c, agentID, plan)
}

package agent

import (
	"context"
	"net/http"
	"time"

	"virtualization-platform/backend/media"
	"virtualization-platform/backup-engine"
)

const replicaControlPath = "/v1/replica-transfers/"

type ReplicaPeerCopy struct {
	ReplicaID          string                     `json:"replicaId"`
	SourceStoreID      string                     `json:"sourceStoreId"`
	DestinationStoreID string                     `json:"destinationStoreId"`
	Spec               backup.ReplicaTransferSpec `json:"spec"`
}

func (c ReplicaPeerCopy) Valid() bool {
	return ValidID(c.ReplicaID) && ValidID(c.SourceStoreID) && ValidID(c.DestinationStoreID) && c.Spec.Valid()
}

type ReplicaPeerReceipt struct {
	TransferID string `json:"transferId"`
	ReplicaID  string `json:"replicaId"`
	StoreID    string `json:"storeId"`
	backup.ReplicaTransferReceipt
}

func (r ReplicaPeerReceipt) Valid(id string, input ReplicaPeerCopy) bool {
	return r.TransferID == id && r.ReplicaID == input.ReplicaID && r.StoreID == input.DestinationStoreID &&
		r.ReplicaTransferReceipt.Valid(input.Spec)
}

type replicaPeerToken struct {
	Token string `json:"token"`
}

type replicaPeerPull struct {
	ReplicaID   string                     `json:"replicaId"`
	StoreID     string                     `json:"storeId"`
	Spec        backup.ReplicaTransferSpec `json:"spec"`
	Origin      string                     `json:"origin"`
	Certificate string                     `json:"certificate"`
	Token       string                     `json:"token"`
}

func (i replicaPeerPull) valid() bool {
	endpoint, err := NormalizeEndpoint(i.Origin)
	return err == nil && endpoint == i.Origin && len(i.Certificate) > 0 && len(i.Certificate) <= 64*1024 &&
		ValidID(i.ReplicaID) && ValidID(i.StoreID) && i.Spec.Valid() && ValidToken(i.Token)
}

func (p *ISOPeer) registerReplicas(mux *http.ServeMux, agentID string) {
	const base = replicaControlPath + "{id}/"
	mux.HandleFunc("PUT "+base+"identity", operationHandler(agentID, make(chan struct{}, 2), invalidReplicaTransfer,
		func(_ context.Context, _ string, _ struct{}) (ISOPeerIdentity, error) {
			return ISOPeerIdentity{SHA256: p.pin}, nil
		}, func(string, struct{}) bool { return true }))
	mux.HandleFunc("PUT "+base+"offer", operationHandler(agentID, make(chan struct{}, 2), invalidReplicaTransfer,
		p.offerReplica, func(_ string, input ReplicaOfferRequest) bool { return input.valid() }))
	mux.HandleFunc("PUT "+base+"revoke", operationHandler(agentID, make(chan struct{}, 2), invalidReplicaTransfer,
		p.revokeReplica, func(_ string, input replicaPeerToken) bool { return ValidToken(input.Token) }))
	mux.HandleFunc("PUT "+base+"pull", boundedOperationHandler(agentID, make(chan struct{}, 2), invalidReplicaTransfer,
		p.pullReplica, func(_ string, input replicaPeerPull) bool { return input.valid() }, replicaTransferLimit, 128*1024))
}

// CopyReplicaPoint authorizes a single direct stream between registered agents.
// Only the two authenticated agents handle the disk data.
func (c *Client) CopyReplicaPoint(ctx context.Context, sourceAgent string, destination *Client, destinationAgent, id string,
	input ReplicaPeerCopy,
) (ReplicaPeerReceipt, error) {
	if destination == nil || c.endpoint == destination.endpoint || sourceAgent == destinationAgent ||
		!ValidID(sourceAgent) || !ValidID(destinationAgent) || !ValidID(id) || !input.Valid() {
		return ReplicaPeerReceipt{}, VMError{Code: invalidReplicaTransfer}
	}
	path := replicaControlPath + id + "/"
	var identity ISOPeerIdentity
	if err := destination.jsonOperation(ctx, destinationAgent, path+"identity", struct{}{}, &identity); err != nil {
		return ReplicaPeerReceipt{}, err
	}
	if !media.ValidChecksum(identity.SHA256) {
		return ReplicaPeerReceipt{}, ErrProtocol
	}
	offer := ReplicaOfferRequest{ReplicaID: input.ReplicaID, StoreID: input.SourceStoreID, Spec: input.Spec, DestinationPin: identity.SHA256}
	var token replicaPeerToken
	if err := c.jsonOperation(ctx, sourceAgent, path+"offer", offer, &token); err != nil {
		return ReplicaPeerReceipt{}, err
	}
	if !ValidToken(token.Token) {
		return ReplicaPeerReceipt{}, ErrProtocol
	}
	defer func() {
		revoke, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		defer cancel()
		_ = c.jsonOperation(revoke, sourceAgent, path+"revoke", token, &struct{}{})
	}()
	pull := replicaPeerPull{ReplicaID: input.ReplicaID, StoreID: input.DestinationStoreID, Spec: input.Spec,
		Origin: c.endpoint, Certificate: c.certificate, Token: token.Token}
	request, err := destination.operationRequest(ctx, destinationAgent, path+"pull", pull)
	if err != nil {
		return ReplicaPeerReceipt{}, err
	}
	client := destination.longClient(replicaTransferLimit)
	defer client.CloseIdleConnections()
	var receipt ReplicaPeerReceipt
	if err := requestJSON(client, request, &receipt, 4096); err != nil {
		return ReplicaPeerReceipt{}, err
	}
	if !receipt.Valid(id, input) {
		return ReplicaPeerReceipt{}, ErrProtocol
	}
	return receipt, nil
}

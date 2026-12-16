package agent

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"virtualization-platform/backend/media"
	"virtualization-platform/backup-engine"
)

const (
	replicaPeerPath          = "/v1/replica-peer/"
	replicaPeerMedia         = "application/vnd.bbhyper.disk-replica.v1"
	replicaOfferTTL          = 5 * time.Minute
	replicaTransferLimit     = 12 * time.Hour
	replicaTransferIdle      = 2 * time.Minute
	replicaMaxOffers         = 64
	invalidReplicaTransfer   = "invalid_replica_transfer"
	ReplicaTransferBaseError = "replica_transfer_base"
)

type ReplicaOfferRequest struct {
	ReplicaID      string                     `json:"replicaId"`
	StoreID        string                     `json:"storeId"`
	Spec           backup.ReplicaTransferSpec `json:"spec"`
	DestinationPin string                     `json:"destinationPin"`
}

func (r ReplicaOfferRequest) valid() bool {
	return ValidID(r.ReplicaID) && ValidID(r.StoreID) && r.Spec.Valid() && media.ValidChecksum(r.DestinationPin)
}

type replicaGrant struct {
	request ReplicaOfferRequest
	digest  [32]byte
	until   time.Time
	cancel  context.CancelFunc
}

type replicaRepository interface {
	CheckReplicaTransfer(backup.ReplicaTransferSpec) error
	WriteReplicaPoint(context.Context, io.Writer, backup.ReplicaTransferSpec) error
	ReceiveReplicaPoint(context.Context, io.Reader, backup.ReplicaTransferSpec) (backup.ReplicaTransferReceipt, error)
	Close()
}

type replicaPeer struct {
	open   func(context.Context, string, string, string, bool) (replicaRepository, error)
	lease  func() (io.Closer, error)
	grants map[string]*replicaGrant // guarded by ISOPeer.mu
	sends  chan struct{}
}

func (p *ISOPeer) replicaGrantForPin(pin string, now time.Time) bool {
	if p.replica == nil {
		return false
	}
	for _, grant := range p.replica.grants {
		if grant.request.DestinationPin == pin && now.Before(grant.until) {
			return true
		}
	}
	return false
}

func (p *ISOPeer) offerReplica(ctx context.Context, id string, input ReplicaOfferRequest) (replicaPeerToken, error) {
	if input.DestinationPin == p.pin {
		return replicaPeerToken{}, VMError{Code: invalidReplicaTransfer}
	}
	repository, err := p.replica.open(ctx, input.StoreID, input.Spec.VMID, input.ReplicaID, false)
	if err != nil {
		return replicaPeerToken{}, replicaRepositoryError(err)
	}
	defer repository.Close()
	if err := repository.CheckReplicaTransfer(input.Spec); err != nil {
		return replicaPeerToken{}, replicaRepositoryError(err)
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return replicaPeerToken{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(key[:])
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, grant := range p.replica.grants {
		if !now.Before(grant.until) && grant.cancel == nil {
			delete(p.replica.grants, id)
		}
	}
	if grant := p.replica.grants[id]; grant != nil {
		if grant.request != input {
			return replicaPeerToken{}, VMError{Code: "replica_transfer_conflict"}
		}
		if grant.cancel != nil {
			return replicaPeerToken{}, VMError{Code: "host_busy"}
		}
	} else if len(p.replica.grants) >= replicaMaxOffers {
		return replicaPeerToken{}, VMError{Code: "host_busy"}
	}
	p.replica.grants[id] = &replicaGrant{request: input, digest: sha256.Sum256([]byte(token)), until: now.Add(replicaOfferTTL)}
	return replicaPeerToken{Token: token}, nil
}

func (p *ISOPeer) revokeReplica(_ context.Context, id string, token replicaPeerToken) (struct{}, error) {
	digest := sha256.Sum256([]byte(token.Token))
	p.mu.Lock()
	defer p.mu.Unlock()
	if grant := p.replica.grants[id]; grant != nil && subtle.ConstantTimeCompare(digest[:], grant.digest[:]) == 1 {
		if grant.cancel != nil {
			grant.cancel()
		}
		delete(p.replica.grants, id)
	}
	return struct{}{}, nil
}

func (p *ISOPeer) claimReplicaGrant(id, pin, token string, cancel context.CancelFunc) *replicaGrant {
	digest := sha256.Sum256([]byte(token))
	p.mu.Lock()
	defer p.mu.Unlock()
	grant := p.replica.grants[id]
	if grant == nil || grant.cancel != nil || !time.Now().Before(grant.until) ||
		pin != grant.request.DestinationPin || subtle.ConstantTimeCompare(digest[:], grant.digest[:]) != 1 {
		return nil
	}
	grant.cancel = cancel
	return grant
}

func (p *ISOPeer) serveReplica(w http.ResponseWriter, r *http.Request, id string) {
	w.Header().Set("Cache-Control", "no-store")
	if p.replica == nil || r.Method != http.MethodGet || !ValidID(id) || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 ||
		r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.EscapedPath() != r.URL.Path || r.ContentLength != 0 {
		http.NotFound(w, r)
		return
	}
	token, present := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !present || len(r.Header.Values("Authorization")) != 1 || !ValidToken(token) {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), replicaTransferLimit)
	defer cancel()
	grant := p.claimReplicaGrant(id, isoCertPin(r.TLS.PeerCertificates[0].Raw), token, cancel)
	if grant == nil {
		http.NotFound(w, r)
		return
	}
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.replica.grants[id] == grant {
			delete(p.replica.grants, id)
		}
	}()
	select {
	case p.replica.sends <- struct{}{}:
		defer func() { <-p.replica.sends }()
	default:
		writeVM(w, http.StatusServiceUnavailable, VMError{Code: "host_busy"})
		return
	}
	request := grant.request
	lease, err := p.replica.lease()
	if err != nil {
		status, reason := replicaLeaseFailure(err)
		writeVM(w, status, reason)
		return
	}
	defer lease.Close()
	repository, err := p.replica.open(ctx, request.StoreID, request.Spec.VMID, request.ReplicaID, false)
	if err != nil {
		writeVM(w, http.StatusConflict, replicaRepositoryError(err))
		return
	}
	defer repository.Close()
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(replicaTransferIdle))
	w.Header().Set("Content-Type", replicaPeerMedia)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := controller.Flush(); err != nil {
		return
	}
	stream := &replicaPeerWriter{ctx: ctx, output: w, controller: controller}
	// A partial HTTP response must never appear to be a completed transfer.
	if err := repository.WriteReplicaPoint(ctx, stream, request.Spec); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func (p *ISOPeer) pullReplica(ctx context.Context, id string, input replicaPeerPull) (ReplicaPeerReceipt, error) {
	lease, err := p.replica.lease()
	if err != nil {
		_, reason := replicaLeaseFailure(err)
		return ReplicaPeerReceipt{}, reason
	}
	defer lease.Close()
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	client, err := p.peerHTTPClient(input.Certificate, input.Token)
	if err != nil {
		return ReplicaPeerReceipt{}, VMError{Code: invalidReplicaTransfer}
	}
	defer client.CloseIdleConnections()
	request, err := http.NewRequestWithContext(readCtx, http.MethodGet, input.Origin+replicaPeerPath+id, nil)
	if err != nil {
		return ReplicaPeerReceipt{}, err
	}
	response, err := serviceRequest(client, request)
	if err != nil {
		return ReplicaPeerReceipt{}, VMError{Code: "replica_transfer_interrupted"}
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusServiceUnavailable {
		return ReplicaPeerReceipt{}, VMError{Code: "host_busy"}
	}
	if response.StatusCode == http.StatusInternalServerError {
		return ReplicaPeerReceipt{}, VMError{Code: "replica_transfer_unavailable"}
	}
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != replicaPeerMedia ||
		response.Header.Get("Content-Encoding") != "" {
		return ReplicaPeerReceipt{}, VMError{Code: "replica_transfer_interrupted"}
	}
	repository, err := p.replica.open(ctx, input.StoreID, input.Spec.VMID, input.ReplicaID, true)
	if err != nil {
		return ReplicaPeerReceipt{}, replicaRepositoryError(err)
	}
	defer repository.Close()
	reader := &replicaPeerReader{input: response.Body, cancel: cancel}
	receipt, err := repository.ReceiveReplicaPoint(readCtx, bufio.NewReaderSize(reader, 128*1024), input.Spec)
	if err != nil {
		if readCtx.Err() != nil || reader.interrupted {
			return ReplicaPeerReceipt{}, VMError{Code: "replica_transfer_interrupted"}
		}
		return ReplicaPeerReceipt{}, replicaRepositoryError(err)
	}
	return ReplicaPeerReceipt{TransferID: id, ReplicaID: input.ReplicaID, StoreID: input.StoreID, ReplicaTransferReceipt: receipt}, nil
}

// The reboot guard belongs to the host. A missing guard directory says
// nothing about the existence of the requested replication point.
func replicaLeaseFailure(err error) (int, VMError) {
	if errors.Is(err, backup.ErrBusy) {
		return http.StatusServiceUnavailable, VMError{Code: "host_busy"}
	}
	return http.StatusInternalServerError, VMError{Code: "replica_transfer_unavailable"}
}

func replicaRepositoryError(err error) VMError {
	switch {
	case errors.Is(err, backup.ErrReplicaTransferBase):
		return VMError{Code: ReplicaTransferBaseError}
	case errors.Is(err, backup.ErrBusy):
		return VMError{Code: "host_busy"}
	case errors.Is(err, backup.ErrIntegrity):
		return VMError{Code: "replica_transfer_integrity"}
	case errors.Is(err, backup.ErrRepositoryCapacity):
		return VMError{Code: "replica_transfer_capacity"}
	case errors.Is(err, os.ErrNotExist):
		return VMError{Code: "replica_transfer_missing"}
	default:
		return VMError{Code: "replica_transfer_unavailable"}
	}
}

type replicaPeerWriter struct {
	ctx        context.Context
	output     io.Writer
	controller *http.ResponseController
}

func (w *replicaPeerWriter) Write(data []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	_ = w.controller.SetWriteDeadline(time.Now().Add(replicaTransferIdle))
	return w.output.Write(data)
}

type replicaPeerReader struct {
	input       io.Reader
	cancel      context.CancelFunc
	interrupted bool
}

func (r *replicaPeerReader) Read(data []byte) (int, error) {
	timer := time.AfterFunc(replicaTransferIdle, r.cancel)
	defer timer.Stop()
	n, err := r.input.Read(data)
	if err != nil && err != io.EOF {
		r.interrupted = true
	}
	return n, err
}

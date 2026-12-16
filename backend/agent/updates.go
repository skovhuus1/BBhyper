package agent

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"reflect"
	"time"

	"virtualization-platform/update-engine"
)

const UpdateDeliveryTimeout = 12 * time.Minute

type UpdateReceiver struct {
	cache       string
	policy      update.Policy
	keys        []ed25519.PublicKey
	paths       UpdateNodePaths
	slot        chan struct{}
	bootControl func(context.Context, update.BootNodeCommand) (update.BootNodeUpdate, error)
	bootReboot  bool
}

type UpdateNodePaths struct {
	SystemRoot   string
	Transactions string
}

func NewUpdateReceiver(cache, installed, channel string, keys []ed25519.PublicKey, override ...UpdateNodePaths) (*UpdateReceiver, error) {
	if cache == "" || !update.ValidVersion(installed) || !update.ValidChannel(channel) || len(keys) == 0 {
		return nil, errors.New("node update cache, version, channel and signing keys are required")
	}
	paths := UpdateNodePaths{SystemRoot: "/", Transactions: defaultNodeUpdateTransactions}
	if len(override) != 0 {
		paths = override[0]
		if paths.SystemRoot == "" || paths.Transactions == "" {
			return nil, errors.New("node system root and transaction directory are required")
		}
	}
	return &UpdateReceiver{cache: cache, policy: update.Policy{InstalledVersion: installed, Channel: channel}, keys: keys,
		paths: paths, slot: make(chan struct{}, 1)}, nil
}

func authorizeNodeUpdate(w http.ResponseWriter, r *http.Request, agentID string) bool {
	return authorizeControlRequest(w, r, agentID, update.ValidID)
}
func authorizeControlRequest(w http.ResponseWriter, r *http.Request, agentID string, valid func(string) bool) bool {
	switch {
	case !verifiedControllerTLS(r):
		writeVM(w, http.StatusForbidden, VMError{"update_mtls_required"})
	case r.Header.Get("X-BBHyper-Agent-ID") != agentID || len(r.Header.Values("X-BBHyper-Agent-ID")) != 1:
		writeVM(w, http.StatusConflict, VMError{"host_identity"})
	case !valid(r.PathValue("id")):
		writeVM(w, http.StatusBadRequest, VMError{"invalid_update_request"})
	default:
		return true
	}
	return false
}

func updateDeliveryHandler(agentID string, receiver *UpdateReceiver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorizeNodeUpdate(w, r, agentID) {
			return
		}
		id := r.PathValue("id")
		if r.Method == http.MethodPut {
			contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || contentType != update.DeliveryMediaType || r.ContentLength <= 0 || r.ContentLength > update.MaxDeliveryBytes {
				writeVM(w, http.StatusBadRequest, VMError{"invalid_update_request"})
				return
			}
		}
		select {
		case receiver.slot <- struct{}{}:
			defer func() { <-receiver.slot }()
		default:
			writeVM(w, http.StatusServiceUnavailable, VMError{"host_busy"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), UpdateDeliveryTimeout)
		defer cancel()
		deadline, _ := ctx.Deadline()
		controller := http.NewResponseController(w)
		if err := controller.SetWriteDeadline(deadline); err != nil {
			writeVM(w, http.StatusServiceUnavailable, VMError{"update_delivery_interrupted"})
			return
		}
		var result update.StagedUpdate
		var err error
		if r.Method == http.MethodPut {
			if err := controller.SetReadDeadline(deadline); err != nil {
				writeVM(w, http.StatusServiceUnavailable, VMError{"update_delivery_interrupted"})
				return
			}
			defer controller.SetReadDeadline(time.Time{})
			body := http.MaxBytesReader(w, r.Body, update.MaxDeliveryBytes)
			defer body.Close()
			result, err = update.ReceiveDelivery(ctx, body, r.ContentLength, receiver.cache, id, receiver.policy, receiver.keys)
		} else {
			result, err = update.CachedDeliveryStatus(ctx, receiver.cache, id, receiver.policy, receiver.keys)
		}
		switch {
		case err == nil:
			writeVM(w, http.StatusOK, result)
		case errors.Is(err, update.ErrDeliveryMissing):
			writeVM(w, http.StatusNotFound, VMError{"update_delivery_missing"})
		case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled), errors.Is(err, io.ErrUnexpectedEOF):
			writeVM(w, http.StatusServiceUnavailable, VMError{"update_delivery_interrupted"})
		default:
			writeVM(w, http.StatusUnprocessableEntity, VMError{"update_delivery_rejected"})
		}
	}
}

func (c *Client) DeliverUpdate(ctx context.Context, agentID string, delivery *update.Delivery) (update.StagedUpdate, error) {
	if delivery == nil || !ValidID(agentID) || !update.ValidID(delivery.ID) {
		return update.StagedUpdate{}, VMError{"invalid_update_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, UpdateDeliveryTimeout)
	defer cancel()
	stream := c.updateHTTPClient()
	defer stream.CloseIdleConnections()
	result, err := c.deliveryOperation(ctx, stream, agentID, delivery, http.MethodGet)
	var failure VMError
	if !errors.As(err, &failure) || failure.Code != "update_delivery_missing" {
		return result, err
	}
	return c.deliveryOperation(ctx, stream, agentID, delivery, http.MethodPut)
}

func (c *Client) updateHTTPClient() *http.Client {
	stream := *c.client
	transport := c.client.Transport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = UpdateDeliveryTimeout
	transport.ExpectContinueTimeout = 2 * time.Second
	stream.Transport = transport
	stream.Timeout = 0
	return &stream
}

func (c *Client) deliveryOperation(ctx context.Context, stream *http.Client, agentID string, delivery *update.Delivery, method string) (update.StagedUpdate, error) {
	var body io.Reader
	if method == http.MethodPut {
		body = io.NopCloser(delivery)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.endpoint+"/v1/updates/"+delivery.ID, body)
	if err != nil {
		return update.StagedUpdate{}, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("X-BBHyper-Agent-ID", agentID)
	if method == http.MethodPut {
		request.ContentLength = delivery.Size
		request.Header.Set("Content-Type", update.DeliveryMediaType)
		request.Header.Set("Expect", "100-continue")
	}
	response, err := serviceRequest(stream, request)
	if err != nil {
		return update.StagedUpdate{}, err
	}
	defer response.Body.Close()
	var result update.StagedUpdate
	if err := readUpdateResponse(response, &result); err != nil {
		return update.StagedUpdate{}, err
	}
	if result.ID != delivery.ID || !reflect.DeepEqual(result.Manifest, delivery.Manifest) {
		return update.StagedUpdate{}, ErrProtocol
	}
	return result, nil
}

func readUpdateResponse(response *http.Response, result any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(nil, response.Body, 128*1024))
	if response.StatusCode != http.StatusOK {
		var failure VMError
		if decoder.Decode(&failure) == nil && decoder.Decode(new(any)) == io.EOF && failure.Code != "" {
			return failure
		}
		return &HTTPError{Status: response.StatusCode}
	}
	if decoder.Decode(result) != nil || decoder.Decode(new(any)) != io.EOF {
		return ErrProtocol
	}
	return nil
}

package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"time"

	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

type ISOPeerIdentity struct {
	SHA256 string `json:"sha256"`
}

type ISOPeerPull struct {
	Name        string   `json:"name"`
	Origin      string   `json:"origin"`
	Certificate string   `json:"certificate"`
	Offer       ISOOffer `json:"offer"`
	StorageID   string   `json:"storageId,omitempty"`
}

type isoOfferRevocation struct {
	Token string `json:"token"`
}

func (i ISOPeerPull) valid() bool {
	origin, err := NormalizeEndpoint(i.Origin)
	return err == nil && origin == i.Origin && compute.ValidMediaName(i.Name) && i.Offer.valid() &&
		i.Certificate != "" && len(i.Certificate) <= 64*1024 && (i.StorageID == "" || ValidID(i.StorageID))
}

func (p *ISOPeer) register(mux *http.ServeMux, agentID string, importer *media.Downloader) {
	const base = "/v1/iso-transfers/{id}/"
	mux.HandleFunc("PUT "+base+"identity", operationHandler(agentID, make(chan struct{}, 2), "invalid_iso",
		func(_ context.Context, _ string, _ struct{}) (ISOPeerIdentity, error) {
			return ISOPeerIdentity{SHA256: p.pin}, nil
		},
		func(string, struct{}) bool { return true }))
	mux.HandleFunc("PUT "+base+"offer", timedOperationHandler(agentID, make(chan struct{}, 1), "invalid_iso", p.prepare,
		func(_ string, input ISOOfferRequest) bool { return input.valid() }, compute.ISOShareTimeout))
	mux.HandleFunc("PUT "+base+"revoke", operationHandler(agentID, make(chan struct{}, 2), "invalid_iso",
		func(_ context.Context, id string, input isoOfferRevocation) (struct{}, error) {
			p.revoke(id, input.Token)
			return struct{}{}, nil
		}, func(_ string, input isoOfferRevocation) bool { return ValidToken(input.Token) }))
	mux.HandleFunc("PUT "+base+"pull", p.receive(agentID, importer))
}

func (p *ISOPeer) receive(agentID string, importer *media.Downloader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-BBHyper-Agent-ID") != agentID {
			writeVM(w, http.StatusConflict, VMError{"host_identity"})
			return
		}
		id := r.PathValue("id")
		body := http.MaxBytesReader(w, r.Body, 128*1024)
		defer body.Close()
		decoder := json.NewDecoder(body)
		decoder.DisallowUnknownFields()
		var input ISOPeerPull
		if r.Header.Get("Content-Type") != "application/json" || !ValidID(id) || decoder.Decode(&input) != nil ||
			decoder.Decode(new(any)) != io.EOF || !input.valid() {
			writeVM(w, http.StatusBadRequest, media.Error{Code: "invalid_iso"})
			return
		}
		client, err := p.peerHTTPClient(input.Certificate, input.Offer.Token)
		if err != nil {
			writeVM(w, http.StatusBadRequest, media.Error{Code: "invalid_iso_source"})
			return
		}
		defer client.CloseIdleConnections()
		streamISOResult(w, r, func(ctx context.Context, report func(media.Progress) error) (media.Result, error) {
			result, err := importer.PullPeerISOTo(ctx, id, input.Name, input.Offer.SHA256, input.Origin+isoPeerPath+id, input.StorageID, client, report)
			if err == nil && result.Bytes != input.Offer.Bytes {
				return media.Result{}, media.Error{Code: "iso_checksum"}
			}
			return result, err
		})
	}
}

type isoPeerAuthorization struct {
	upstream *http.Transport
	token    string
}

func (t isoPeerAuthorization) RoundTrip(request *http.Request) (*http.Response, error) {
	forward := request.Clone(request.Context())
	forward.Header.Set("Authorization", "Bearer "+t.token)
	return t.upstream.RoundTrip(forward)
}

func (t isoPeerAuthorization) CloseIdleConnections() { t.upstream.CloseIdleConnections() }

func (p *ISOPeer) peerHTTPClient(certificate, token string) (*http.Client, error) {
	trust := x509.NewCertPool()
	if !trust.AppendCertsFromPEM([]byte(certificate)) {
		return nil, ErrConfiguration
	}
	transport := &http.Transport{
		DialContext: (&net.Dialer{Timeout: 4 * time.Second}).DialContext, TLSHandshakeTimeout: 6 * time.Second,
		ResponseHeaderTimeout: 35 * time.Second, IdleConnTimeout: 15 * time.Second, DisableCompression: true,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: trust,
			GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &p.certificate, nil }},
	}
	return &http.Client{Transport: isoPeerAuthorization{upstream: transport, token: token},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

func (c *Client) ISODestinationIdentity(ctx context.Context, agentID, id string) (ISOPeerIdentity, error) {
	var result ISOPeerIdentity
	if !ValidID(agentID) || !ValidID(id) {
		return result, VMError{"invalid_iso"}
	}
	err := c.jsonOperation(ctx, agentID, "/v1/iso-transfers/"+id+"/identity", struct{}{}, &result)
	if err == nil && !media.ValidChecksum(result.SHA256) {
		return ISOPeerIdentity{}, ErrProtocol
	}
	return result, err
}

func (c *Client) OfferISO(ctx context.Context, agentID, id string, input ISOOfferRequest) (ISOOffer, error) {
	var result ISOOffer
	if !ValidID(agentID) || !ValidID(id) || !input.valid() {
		return result, VMError{"invalid_iso"}
	}
	request, err := c.operationRequest(ctx, agentID, "/v1/iso-transfers/"+id+"/offer", input)
	if err != nil {
		return result, err
	}
	client := c.longClient(compute.ISOShareTimeout)
	defer client.CloseIdleConnections()
	err = requestJSON(client, request, &result, 4096)
	if err == nil && !result.valid() {
		return ISOOffer{}, ErrProtocol
	}
	return result, err
}

func (c *Client) RevokeISO(ctx context.Context, agentID, id, token string) error {
	if !ValidID(agentID) || !ValidID(id) || !ValidToken(token) {
		return VMError{"invalid_iso"}
	}
	return c.jsonOperation(ctx, agentID, "/v1/iso-transfers/"+id+"/revoke", isoOfferRevocation{Token: token}, &struct{}{})
}

func (c *Client) ISOPeerPullFrom(name string, offer ISOOffer) ISOPeerPull {
	return ISOPeerPull{Name: name, Origin: c.endpoint, Certificate: c.certificate, Offer: offer}
}

func (c *Client) PullISO(ctx context.Context, agentID, id string, input ISOPeerPull, report func(media.Progress) error) (media.Result, error) {
	if !ValidID(agentID) || !ValidID(id) || !input.valid() {
		return media.Result{}, VMError{"invalid_iso"}
	}
	request, err := c.operationRequest(ctx, agentID, "/v1/iso-transfers/"+id+"/pull", input)
	if err != nil {
		return media.Result{}, err
	}
	expected := media.Request{Name: input.Name, SHA256: input.Offer.SHA256, StorageID: input.StorageID, Temporary: true}
	result, err := c.requestISOStream(request, expected, report)
	if err == nil && (result.Bytes != input.Offer.Bytes || result.Policy == media.Temporary && result.CacheID == "") {
		return media.Result{}, ErrProtocol
	}
	return result, err
}

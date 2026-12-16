package agent

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"virtualization-platform/cluster-engine"
)

var ErrConfiguration = errors.New("invalid agent address, token or TLS certificate")

type HTTPError struct{ Status int }

func (e *HTTPError) Error() string { return fmt.Sprintf("BBhyper agent returned HTTP %d", e.Status) }

type Client struct {
	endpoint    string
	certificate string
	token       string
	client      *http.Client
}

func NormalizeEndpoint(raw string) (string, error) {
	endpoint, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || len(endpoint.Host) > 259 || endpoint.User != nil ||
		endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" || endpoint.RawPath != "" ||
		endpoint.Opaque != "" || (endpoint.Path != "" && endpoint.Path != "/") || strings.Contains(endpoint.Hostname(), "%") {
		return "", ErrConfiguration
	}
	port := endpoint.Port()
	if port == "" {
		port = "443"
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return "", ErrConfiguration
	}
	return "https://" + net.JoinHostPort(strings.ToLower(endpoint.Hostname()), strconv.FormatUint(number, 10)), nil
}

func NewClient(endpoint, token, certificate string, identity *tls.Certificate) (*Client, error) {
	endpoint, err := NormalizeEndpoint(endpoint)
	if err != nil || !ValidToken(token) || len(certificate) == 0 || len(certificate) > 64*1024 {
		return nil, ErrConfiguration
	}
	trust := x509.NewCertPool()
	if !trust.AppendCertsFromPEM([]byte(certificate)) {
		return nil, ErrConfiguration
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: trust}
	if identity != nil {
		tlsConfig.Certificates = []tls.Certificate{*identity}
	}
	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 4 * time.Second}).DialContext,
		TLSClientConfig:       tlsConfig,
		TLSHandshakeTimeout:   4 * time.Second,
		ResponseHeaderTimeout: 35 * time.Second,
		IdleConnTimeout:       15 * time.Second,
	}
	return &Client{endpoint: endpoint, certificate: certificate, token: token, client: &http.Client{
		Transport: transport, Timeout: 38 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *Client) Inventory(ctx context.Context) (Snapshot, error) {
	return c.InventorySince(ctx, cluster.HAEventCursor{})
}

func (c *Client) InventorySince(ctx context.Context, cursor cluster.HAEventCursor) (Snapshot, error) {
	if !cursor.Valid() {
		return Snapshot{}, ErrProtocol
	}
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+"/v1/inventory", nil)
	if err != nil {
		return Snapshot{}, err
	}
	if cursor != (cluster.HAEventCursor{}) {
		request.URL.RawQuery = url.Values{"haCluster": {cursor.ClusterID}, "haQuorum": {cursor.QuorumID},
			"haAfter": {strconv.FormatInt(cursor.Revision, 10)}}.Encode()
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+c.token)
	response, err := serviceRequest(c.client, request)
	if err != nil {
		return Snapshot{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Snapshot{}, &HTTPError{Status: response.StatusCode}
	}
	const maxInventoryBytes = 32 * 1024 * 1024
	decoder := json.NewDecoder(http.MaxBytesReader(nil, response.Body, maxInventoryBytes))
	var snapshot Snapshot
	if err := decoder.Decode(&snapshot); err != nil {
		return Snapshot{}, fmt.Errorf("decode host inventory: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return Snapshot{}, ErrProtocol
	}
	if snapshot.HAFailovers != nil && !snapshot.HAFailovers.Valid(snapshot.AgentID, cursor) {
		return Snapshot{}, ErrProtocol
	}
	if response.TLS != nil && len(response.TLS.PeerCertificates) > 0 {
		snapshot.AgentCertificateExpiresUnix = response.TLS.PeerCertificates[0].NotAfter.Unix()
	}
	return snapshot, snapshot.Validate()
}

func (c *Client) CreateVM(ctx context.Context, agentID, id string, input VMRequest) (VMResult, error) {
	if !ValidID(agentID) || !input.Valid(id) {
		return VMResult{}, VMError{"invalid_vm"}
	}
	return c.vmOperation(ctx, agentID, id, "/v1/vms/"+id, input, input.UbuntuProfile != nil)
}

func (c *Client) FinishInstallation(ctx context.Context, agentID, id string, input FinishInstallationInput) (VMResult, error) {
	if !ValidID(agentID) || !ValidID(id) || !input.Valid() {
		return VMResult{}, VMError{"invalid_installation"}
	}
	return c.vmOperation(ctx, agentID, id, "/v1/vms/"+id+"/finish-installation", input, false)
}

func (c *Client) vmOperation(ctx context.Context, agentID, id, path string, input any, starting bool) (VMResult, error) {
	var result VMResult
	if err := c.jsonOperation(ctx, agentID, path, input, &result); err != nil {
		return VMResult{}, err
	}
	if result.ID != id {
		return VMResult{}, ErrProtocol
	}
	switch result.State {
	case "stopped", "running", "suspended", "stopping", "crashed", "unknown":
		return result, nil
	case "starting":
		if starting {
			return result, nil
		}
	}
	return VMResult{}, ErrProtocol
}

func (c *Client) jsonOperation(ctx context.Context, agentID, path string, input, result any) error {
	return c.jsonOperationLimit(ctx, agentID, path, input, result, 4096)
}

func (c *Client) jsonOperationLimit(ctx context.Context, agentID, path string, input, result any, limit int64) error {
	request, err := c.operationRequest(ctx, agentID, path, input)
	if err != nil {
		return err
	}
	return requestJSON(c.client, request, result, limit)
}

func requestJSON(client *http.Client, request *http.Request, result any, limit int64) error {
	response, err := serviceRequest(client, request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	decoder := json.NewDecoder(http.MaxBytesReader(nil, response.Body, limit))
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

func (c *Client) longClient(timeout time.Duration) *http.Client {
	client := *c.client
	if base, ok := client.Transport.(*http.Transport); ok {
		transport := base.Clone()
		transport.ResponseHeaderTimeout = timeout + 12*time.Second
		client.Transport = transport
	}
	client.Timeout = timeout + 16*time.Second
	return &client
}

func (c *Client) operationRequest(ctx context.Context, agentID, path string, input any) (*http.Request, error) {
	body, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	return c.operationRequestBytes(ctx, agentID, path, body)
}

func (c *Client) operationRequestBytes(ctx context.Context, agentID, path string, body []byte) (*http.Request, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, c.endpoint+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("X-BBHyper-Agent-ID", agentID)
	return request, nil
}

func (c *Client) Close() { c.client.CloseIdleConnections() }

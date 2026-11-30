package agent

import (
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
)

var ErrConfiguration = errors.New("invalid agent address, token or TLS certificate")

type HTTPError struct{ Status int }

func (e *HTTPError) Error() string { return fmt.Sprintf("BBhyper agent returned HTTP %d", e.Status) }

type Client struct {
	endpoint string
	token    string
	client   *http.Client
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
		ResponseHeaderTimeout: 11 * time.Second,
		IdleConnTimeout:       15 * time.Second,
	}
	return &Client{endpoint: endpoint, token: token, client: &http.Client{
		Transport: transport, Timeout: 14 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *Client) Inventory(ctx context.Context) (Snapshot, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+"/v1/inventory", nil)
	if err != nil {
		return Snapshot{}, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+c.token)
	response, err := c.client.Do(request)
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
	return snapshot, snapshot.Validate()
}

func (c *Client) Close() { c.client.CloseIdleConnections() }

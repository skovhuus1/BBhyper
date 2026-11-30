package providers

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

type Kind string

const (
	PVE Kind = "pve"
	PDM Kind = "pdm"
	PBS Kind = "pbs"
)

type Configuration struct {
	Kind        Kind
	Endpoint    string
	TokenID     string
	TokenSecret string
	CA          string
}

type Resource struct {
	Kind        string   `json:"kind"`
	ExternalID  string   `json:"externalId"`
	Name        string   `json:"name"`
	Node        string   `json:"node,omitempty"`
	Status      string   `json:"status"`
	VMID        *int     `json:"vmid,omitempty"`
	IsTemplate  bool     `json:"isTemplate,omitempty"`
	CPUFraction *float64 `json:"cpuFraction,omitempty"`
	CPUCapacity *float64 `json:"cpuCapacity,omitempty"`
	MemoryBytes *int64   `json:"memoryBytes,omitempty"`
	TotalMemory *int64   `json:"totalMemory,omitempty"`
	DiskBytes   *int64   `json:"diskBytes,omitempty"`
	TotalDisk   *int64   `json:"totalDisk,omitempty"`
	Subtype     string   `json:"subtype,omitempty"`
}

type Snapshot struct {
	Version     string
	ClusterName *string
	Resources   []Resource
}

type Version struct {
	Version string `json:"version"`
}

type Adapter interface {
	Discover(context.Context) (Snapshot, error)
}

type Client struct {
	endpoint   string
	authHeader string
	http       *http.Client
}

var ErrConfiguration = errors.New("invalid provider connection configuration")

func NormalizeEndpoint(raw string) (string, error) {
	endpoint, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" || endpoint.RawPath != "" ||
		endpoint.Opaque != "" || (endpoint.Path != "" && endpoint.Path != "/") {
		return "", fmt.Errorf("%w: the endpoint must be an HTTPS origin", ErrConfiguration)
	}
	if strings.Contains(endpoint.Hostname(), "%") {
		return "", fmt.Errorf("%w: an IPv6 scope identifier is not supported", ErrConfiguration)
	}
	return "https://" + strings.ToLower(endpoint.Host), nil
}

func NewClient(configuration Configuration) (*Client, error) {
	endpoint, err := NormalizeEndpoint(configuration.Endpoint)
	if err != nil {
		return nil, err
	}
	if len(configuration.TokenID) == 0 || len(configuration.TokenID) > 256 ||
		strings.Count(configuration.TokenID, "!") != 1 || strings.Count(configuration.TokenID, "@") != 1 ||
		strings.ContainsAny(configuration.TokenID, ":=") ||
		!safeHeaderValue(configuration.TokenID) || len(configuration.TokenSecret) == 0 ||
		len(configuration.TokenSecret) > 1024 || !safeHeaderValue(configuration.TokenSecret) {
		return nil, fmt.Errorf("%w: use a provider API token ID and its secret", ErrConfiguration)
	}
	var authHeader string
	switch configuration.Kind {
	case PVE:
		authHeader = "PVEAPIToken=" + configuration.TokenID + "=" + configuration.TokenSecret
	case PDM:
		authHeader = "PDMAPIToken=" + configuration.TokenID + ":" + configuration.TokenSecret
	case PBS:
		authHeader = "PBSAPIToken=" + configuration.TokenID + ":" + configuration.TokenSecret
	default:
		return nil, fmt.Errorf("%w: unknown provider type", ErrConfiguration)
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if strings.TrimSpace(configuration.CA) != "" {
		tlsConfig.RootCAs = x509.NewCertPool()
		if !tlsConfig.RootCAs.AppendCertsFromPEM([]byte(configuration.CA)) {
			return nil, fmt.Errorf("%w: the supplied TLS certificate is not valid PEM", ErrConfiguration)
		}
	}
	transport := &http.Transport{
		DialContext:     (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig: tlsConfig, TLSHandshakeTimeout: 5 * time.Second,
		ResponseHeaderTimeout: 12 * time.Second, IdleConnTimeout: 30 * time.Second,
		MaxIdleConnsPerHost: 2, ForceAttemptHTTP2: true,
	}
	return &Client{
		endpoint: endpoint, authHeader: authHeader,
		http: &http.Client{
			Transport: transport, Timeout: 20 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func safeHeaderValue(value string) bool {
	for _, character := range value {
		if unicode.IsControl(character) || unicode.IsSpace(character) {
			return false
		}
	}
	return true
}

type HTTPError struct {
	Status int
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("provider returned HTTP %d", e.Status)
}

func (c *Client) Get(ctx context.Context, path string, output any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+"/api2/json"+path, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", c.authHeader)
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		return &HTTPError{Status: response.StatusCode}
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
		return fmt.Errorf("decode provider response: %w", err)
	}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return errors.New("provider response does not contain data")
	}
	return json.Unmarshal(envelope.Data, output)
}

func (c *Client) Close() {
	c.http.CloseIdleConnections()
}

func (c *Client) Version(ctx context.Context) (string, error) {
	var version Version
	if err := c.Get(ctx, "/version", &version); err != nil {
		return "", err
	}
	if version.Version == "" {
		return "", errors.New("provider did not report a version")
	}
	return version.Version, nil
}

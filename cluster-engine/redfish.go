package cluster

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	clientv3 "go.etcd.io/etcd/client/v3"
)

var errRedfishFence = errors.New("Redfish could not confirm the registered physical system is powered off")

var redfishSystemPath = regexp.MustCompile(`^/redfish/v1/Systems/[A-Za-z0-9._-]{1,128}$`)

type redfishTarget struct {
	ClusterID  string `json:"clusterId"`
	Origin     string `json:"origin"`
	SystemPath string `json:"systemPath"`
	SystemUUID string `json:"systemUuid"`
	Username   string `json:"username"`
}

type redfishFencer struct {
	store   *OwnershipStore
	handoff Handoff
	target  redfishTarget
	origin  *url.URL
	client  *http.Client
	secret  string
}

type redfishSystem struct {
	Path               string                        `json:"@odata.id"`
	UUID               string                        `json:"UUID"`
	SystemType         string                        `json:"SystemType"`
	PowerState         string                        `json:"PowerState"`
	PowerRestorePolicy string                        `json:"PowerRestorePolicy"`
	Actions            map[string]redfishResetAction `json:"Actions"`
}

type redfishResetAction struct {
	Target      string   `json:"target"`
	ResetValues []string `json:"ResetType@Redfish.AllowableValues"`
}

func newRedfishFencer(store *OwnershipStore, move Handoff, target redfishTarget, trust *x509.CertPool, secret string) (*redfishFencer, error) {
	if store == nil || !move.valid() || move.LiveMigration || move.Previous.Owner.NodeID == move.Destination.NodeID ||
		target.ClusterID != move.Previous.VM.ClusterID || trust == nil {
		return nil, ErrOwnershipConflict
	}
	origin, err := url.Parse(target.Origin)
	target.SystemUUID = strings.ToLower(target.SystemUUID)
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil ||
		(origin.Path != "" && origin.Path != "/") || origin.RawPath != "" || origin.ForceQuery ||
		origin.RawQuery != "" || origin.Fragment != "" || !validRedfishSystem(target.SystemPath) ||
		!uuidPattern.MatchString(target.SystemUUID) || target.SystemUUID == "00000000-0000-0000-0000-000000000000" ||
		target.SystemUUID == "ffffffff-ffff-ffff-ffff-ffffffffffff" ||
		target.Username == "" || len(target.Username) > 256 || strings.ContainsRune(target.Username, ':') ||
		strings.ContainsFunc(target.Username, unicode.IsControl) || secret == "" || len(secret) > 4096 ||
		strings.ContainsFunc(secret, unicode.IsControl) {
		return nil, errRedfishFence
	}
	transport := &http.Transport{
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: trust},
		ResponseHeaderTimeout: 4 * time.Second,
	}
	return &redfishFencer{
		store: store, handoff: move, target: target, origin: origin, secret: secret,
		client: &http.Client{Transport: transport, Timeout: 5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

func (f *redfishFencer) Fence(ctx context.Context, move Handoff) (FenceProof, error) {
	if move != f.handoff {
		return FenceProof{}, ErrOwnershipConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	var off, requested bool
	for {
		state, err := f.readSystem(ctx)
		if err != nil {
			return FenceProof{}, err
		}
		switch state.PowerState {
		case "Off":
			if off {
				if err := f.authorize(ctx, move); err != nil {
					return FenceProof{}, err
				}
				return FenceProof{Handoff: move, Evidence: "redfish-power-off:" + f.target.SystemUUID}, nil
			}
			off = true
		case "On", "Paused":
			off = false
			if !requested {
				if err := f.powerOff(ctx, move, state.Actions["#ComputerSystem.Reset"]); err != nil {
					return FenceProof{}, err
				}
				requested = true
			}
		case "PoweringOn", "PoweringOff":
			off = false
		default:
			return FenceProof{}, errRedfishFence
		}
		select {
		case <-ctx.Done():
			return FenceProof{}, fmt.Errorf("%w: %w", errRedfishFence, ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (f *redfishFencer) authorize(ctx context.Context, move Handoff, extra ...clientv3.Cmp) error {
	current, revision, err := f.store.read(ctx, move.Previous.VM)
	if err != nil {
		return err
	}
	if current.Claim != move.Previous || current.Pending == nil || *current.Pending != move {
		return ErrOwnershipConflict
	}
	if move.HAApproval != "" {
		return f.store.authorizeHAHandoff(ctx, move, revision, extra...)
	}
	return nil
}

func (f *redfishFencer) readSystem(ctx context.Context) (redfishSystem, error) {
	response, err := f.request(ctx, http.MethodGet, f.target.SystemPath, "")
	if err != nil {
		return redfishSystem{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return redfishSystem{}, fmt.Errorf("%w: system returned HTTP %d", errRedfishFence, response.StatusCode)
	}
	const maximum = 512 << 10
	var system redfishSystem
	raw, err := io.ReadAll(io.LimitReader(response.Body, maximum+1))
	if err != nil || len(raw) > maximum || json.Unmarshal(raw, &system) != nil ||
		!f.sameResource(system.Path, f.target.SystemPath) || system.SystemType != "Physical" ||
		!strings.EqualFold(system.UUID, f.target.SystemUUID) || system.PowerRestorePolicy != "AlwaysOff" {
		return redfishSystem{}, errRedfishFence
	}
	return system, nil
}

func (f *redfishFencer) powerOff(ctx context.Context, move Handoff, action redfishResetAction) error {
	path := f.target.SystemPath + "/Actions/ComputerSystem.Reset"
	if !f.sameResource(action.Target, path) ||
		(action.ResetValues != nil && !slices.Contains(action.ResetValues, "ForceOff")) {
		return errRedfishFence
	}
	var readiness []clientv3.Cmp
	if move.HAPlacement {
		var err error
		readiness, err = f.store.compareFreshHAReadiness(ctx, move)
		if err != nil {
			return err
		}
	}
	if err := f.authorize(ctx, move, readiness...); err != nil {
		return err
	}
	response, err := f.request(ctx, http.MethodPost, path, `{"ResetType":"ForceOff"}`)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK, http.StatusAccepted, http.StatusNoContent:
		return nil
	default:
		return fmt.Errorf("%w: reset returned HTTP %d", errRedfishFence, response.StatusCode)
	}
}

func (f *redfishFencer) request(ctx context.Context, method, path, body string) (*http.Response, error) {
	endpoint := *f.origin
	endpoint.Path = path
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), strings.NewReader(body))
	if err != nil {
		return nil, errRedfishFence
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-cache, no-store")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.SetBasicAuth(f.target.Username, f.secret)
	response, err := f.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errRedfishFence, err)
	}
	return response, nil
}

func (f *redfishFencer) sameResource(reference, path string) bool {
	u, err := url.Parse(reference)
	if err != nil || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || u.RawPath != "" || u.Path != path {
		return false
	}
	return (u.Scheme == "" && u.Host == "") || (u.Scheme == "https" && strings.EqualFold(u.Host, f.origin.Host))
}

func validRedfishSystem(path string) bool {
	return redfishSystemPath.MatchString(path) && !strings.HasSuffix(path, "/.") && !strings.HasSuffix(path, "/..")
}

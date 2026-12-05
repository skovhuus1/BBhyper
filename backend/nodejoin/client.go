package nodejoin

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"
)

var ErrDenied = errors.New("management earlier refused or expired this host profile")

func Enroll(ctx context.Context, p Profile, claim Claim) (Receipt, error) {
	if err := p.Validate(); err != nil {
		return Receipt{}, err
	}
	roots, err := p.WebRoots()
	if err != nil {
		return Receipt{}, err
	}
	data, err := json.Marshal(claim)
	if err != nil {
		return Receipt{}, err
	}
	defer clear(data)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, p.Origin+"/api/v1/node-joins/"+p.LaunchID+"/claim", bytes.NewReader(data))
	if err != nil {
		return Receipt{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", p.Origin)
	request.Header.Set("Authorization", "Bearer "+p.Secret)
	transport := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 4 * time.Second}).DialContext,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 20 * time.Second,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return Receipt{}, errors.New("cannot establish trusted HTTPS to BBHyper management")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusForbidden {
		return Receipt{}, ErrDenied
	}
	if response.StatusCode != http.StatusOK {
		return Receipt{}, errors.New("management has yet to confirm the installed agent")
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 8192))
	decoder.DisallowUnknownFields()
	var receipt Receipt
	if err := decoder.Decode(&receipt); err != nil || !PhysicalID(receipt.HostID) {
		return Receipt{}, ErrProfile
	}
	return receipt, nil
}

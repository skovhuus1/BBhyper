package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"testing"
	"time"

	"virtualization-platform/cluster-engine"
)

func TestQuorumObservationRequiresVerifiedHostAndToken(t *testing.T) {
	const node = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	const other = "61f7848f-87fd-408a-a77d-f94f289e5b70"
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{26}, 32))
	check := cluster.QuorumObservation{State: cluster.QuorumUnconfigured, ObservedAt: time.Now().UTC()}
	handler, err := Handler(token, node, nil, nil, nil, nil, nil, nil, nil, nil,
		NativeOperations{QuorumObservation: func(_ context.Context, id string) cluster.QuorumObservation {
			if id != node {
				t.Errorf("unexpected local host identity %s", id)
			}
			return check
		}})
	if err != nil {
		t.Fatal(err)
	}
	server, trust, certificate := startTestAgent(t, handler)
	client, err := NewClient(server.URL, token, trust, certificate)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	response, err := client.QuorumObservation(t.Context(), node)
	if err != nil || response.State != check.State || !response.ObservedAt.Equal(check.ObservedAt) {
		t.Fatalf("read the selected agent: %+v, %v", response, err)
	}
	var mismatch VMError
	if _, err := client.QuorumObservation(t.Context(), other); !errors.As(err, &mismatch) || mismatch.Code != "quorum_host_mismatch" {
		t.Fatalf("a different agent id was accepted: %v", err)
	}

	wrongToken := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{27}, 32))
	incorrect, err := NewClient(server.URL, wrongToken, trust, certificate)
	if err != nil {
		t.Fatal(err)
	}
	defer incorrect.Close()
	var unauthorized *HTTPError
	if _, err := incorrect.QuorumObservation(t.Context(), node); !errors.As(err, &unauthorized) || unauthorized.Status != http.StatusUnauthorized {
		t.Fatalf("a different agent token was accepted: %v", err)
	}
	uncertified, err := NewClient(server.URL, token, trust, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer uncertified.Close()
	if _, err := uncertified.QuorumObservation(t.Context(), node); err == nil {
		t.Fatal("a client without a certificate read the quorum state")
	}
}

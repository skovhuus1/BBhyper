package agent

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

func TestLiveRolloutRelay(t *testing.T) {
	r := compute.RolloutMove{Live: true, Automatic: true, Operation: compute.NewID(), Phase: "stream", Source: compute.NewID(), Target: compute.NewID(), VM: cluster.VM{ClusterID: compute.NewID(), ID: compute.NewID()}, Profile: strings.Repeat("1", 64), Revision: strings.Repeat("2", 64), Challenge: strings.Repeat("3", 64)}
	r.Move = cluster.Handoff{ID: r.Operation, Previous: cluster.Claim{VM: r.VM, Owner: cluster.NodeBoot{NodeID: r.Source, BootID: compute.NewID()}, Generation: 1}, Destination: cluster.NodeBoot{NodeID: r.Target, BootID: compute.NewID()}}
	payload := bytes.Repeat([]byte{7, 0, 9, 10, 255}, 1<<18)
	fixture := func(id string, fail bool) *Client {
		mux := http.NewServeMux()
		mux.HandleFunc("PUT /v1/updates/{id}/stream", liveRolloutHandler(id, func(ctx context.Context, m compute.RolloutMove, in io.Reader, out io.Writer) error {
			if m != r {
				return ErrProtocol
			}
			if in != nil {
				b, err := io.ReadAll(in)
				if err != nil || !bytes.Equal(b, payload) {
					return ErrProtocol
				}
				return nil
			}
			_, err := out.Write(payload)
			if fail {
				return ErrProtocol
			}
			return err
		}))
		server, cert, identity := startTestAgent(t, mux)
		client, err := NewClient(server.URL, strings.Repeat("A", 43), cert, identity)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(client.Close)
		return client
	}
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	source, dest := fixture(r.Source, false), fixture(r.Target, false)
	for _, peer := range []*Client{source, dest} {
		bad := *peer
		httpClient := *peer.client
		transport := httpClient.Transport.(*http.Transport).Clone()
		transport.TLSClientConfig = transport.TLSClientConfig.Clone()
		transport.TLSClientConfig.Certificates = nil
		transport.TLSClientConfig.GetClientCertificate = nil
		httpClient.Transport = transport
		bad.client = &httpClient
		left, right := source, dest
		if peer == source {
			left = &bad
		} else {
			right = &bad
		}
		if err := left.RelayRollout(ctx, right, r); err == nil {
			t.Fatal("relay accepted an unauthenticated peer")
		}
	}
	if err := source.RelayRollout(ctx, dest, r); err != nil {
		t.Fatal(err)
	}
	if err := fixture(r.Source, true).RelayRollout(ctx, dest, r); err == nil {
		t.Fatal("missing source confirmation accepted")
	}
	if err := source.RelayRollout(ctx, fixture(compute.NewID(), false), r); err == nil {
		t.Fatal("another host accepted the stream")
	}
}

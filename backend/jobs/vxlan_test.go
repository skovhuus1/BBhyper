package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"testing"

	"virtualization-platform/backend/agent"
	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
)

func TestVXLANOnlyRollsBackAfterPeerRejection(t *testing.T) {
	first := vxlanEndpoint("192.0.2.1", "192.0.2.2")
	second := vxlanEndpoint("192.0.2.2", "192.0.2.1")
	pair, err := NewVXLANPair(first, second, false)
	if err != nil {
		t.Fatal(err)
	}
	request, err := json.Marshal(pair)
	if err != nil {
		t.Fatal(err)
	}
	fixtures := []struct {
		name       string
		phase      string
		host       VXLANEndpoint
		agentError error
		pending    string
		code       string
		useInverse bool
	}{
		{name: "start with first", host: first, pending: vxlanPeer},
		{name: "apply on peer", phase: vxlanPeer, host: second, pending: vxlanVerify},
		{name: "peer rejection", phase: vxlanPeer, host: second, agentError: agent.VMError{Code: "vxlan_change_rejected"}, pending: vxlanRollback},
		{name: "lost peer response", phase: vxlanPeer, host: second, agentError: context.DeadlineExceeded, code: "vxlan_apply_unconfirmed"},
		{name: "restore first", phase: vxlanRollback, host: first, code: "vxlan_rolled_back", useInverse: true},
		{name: "unconfirmed restore", phase: vxlanRollback, host: first, agentError: agent.ErrProtocol, code: "vxlan_rollback_unconfirmed", useInverse: true},
	}
	for _, test := range fixtures {
		t.Run(test.name, func(t *testing.T) {
			job := Job{ID: compute.NewID(), HostID: first.HostID, OrganizationID: compute.NewID(), Request: request, Phase: test.phase}
			expectedPlan := test.host.VXLANPlan
			if test.useInverse {
				expectedPlan = expectedPlan.Inverse()
			}
			calls := 0
			service := Service{
				applyVXLAN: func(_ context.Context, org, host, id string, input network.VXLANPlan) error {
					calls++
					if org != job.OrganizationID || host != test.host.HostID || id != job.ID || !input.Equal(expectedPlan) {
						t.Fatal("sent a different plan or targeted the wrong endpoint")
					}
					return test.agentError
				},
				inspectVXLAN: func(_ context.Context, org, host, id string, vlan uint16) (network.VXLANObservation, error) {
					if !test.useInverse || org != job.OrganizationID || host != test.host.HostID || id != job.ID || vlan != expectedPlan.VLAN {
						t.Fatal("checked the wrong endpoint after rollback")
					}
					return network.VXLANObservation{VLAN: vlan, Generation: expectedPlan.Generation, State: network.VXLANAbsent}, nil
				},
			}
			_, err := service.changeVXLAN(t.Context(), job)
			var pending vxlanPending
			var rejected agent.VMError
			switch {
			case test.pending != "":
				if !errors.As(err, &pending) || pending.phase != test.pending {
					t.Fatalf("unexpected continuation: %v", err)
				}
			default:
				if !errors.As(err, &rejected) || rejected.Code != test.code {
					t.Fatalf("unexpected failure: %v", err)
				}
			}
			if calls != 1 {
				t.Fatalf("made %d requests in one worker lease", calls)
			}
		})
	}
}

func TestVXLANRequiresBothObservedEndpointsAfterApply(t *testing.T) {
	a := vxlanEndpoint("192.0.2.1", "192.0.2.2")
	b := vxlanEndpoint("192.0.2.2", "192.0.2.1")
	pair, err := NewVXLANPair(a, b, false)
	if err != nil {
		t.Fatal(err)
	}
	request, err := json.Marshal(pair)
	if err != nil {
		t.Fatal(err)
	}
	job := Job{ID: compute.NewID(), HostID: a.HostID, OrganizationID: compute.NewID(), Request: request, Phase: vxlanVerify}
	for _, drift := range []bool{false, true} {
		service := Service{inspectVXLAN: func(_ context.Context, _, host, _ string, vlan uint16) (network.VXLANObservation, error) {
			end := a
			if host == b.HostID {
				end = b
			}
			if drift && host == a.HostID {
				return network.VXLANObservation{VLAN: vlan, Generation: end.Generation, State: network.VXLANAbsent}, nil
			}
			return network.VXLANObservation{VLAN: vlan, Generation: end.Generation, State: network.VXLANReady,
				Underlay: end.Underlay, Binding: end.After}, nil
		}}
		result, err := service.changeVXLAN(t.Context(), job)
		if !drift && (err != nil || result.(VXLANPair).Name != pair.Name) {
			t.Fatalf("matching live tunnels were rejected: %v, %v", result, err)
		}
		if drift {
			var failure agent.VMError
			if !errors.As(err, &failure) || failure.Code != "vxlan_apply_unconfirmed" {
				t.Fatalf("drift on the first host was accepted: %v", err)
			}
		}
	}
}

func TestVXLANPairRejectsMismatchedAndExistingUnrelatedTunnels(t *testing.T) {
	first := vxlanEndpoint("192.0.2.1", "192.0.2.2")
	second := vxlanEndpoint("192.0.2.2", "192.0.2.3")
	if _, err := NewVXLANPair(first, second, false); err == nil {
		t.Fatal("non-reciprocal endpoints were accepted")
	}
	second.After.Peer = first.After.Local
	second.Before = &network.VXLAN{VNI: 99, Local: second.After.Local, Peer: second.After.Peer}
	if _, err := NewVXLANPair(first, second, false); err == nil {
		t.Fatal("a connection plan could overwrite an existing different VNI")
	}
}

func vxlanEndpoint(local, peer string) VXLANEndpoint {
	return VXLANEndpoint{HostID: compute.NewID(), VXLANPreview: network.VXLANPreview{
		VXLANPlan: network.VXLANPlan{VLAN: 203, Generation: network.GroupRevision(local),
			After: &network.VXLAN{VNI: 74203, Local: netip.MustParseAddr(local), Peer: netip.MustParseAddr(peer)}},
		Underlay: &network.VXLANUnderlay{Interface: "eth0", MTU: 1600},
	}}
}

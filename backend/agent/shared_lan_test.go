package agent

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"virtualization-platform/network-engine"
)

func TestSharedLANAgentContract(t *testing.T) {
	const agentID = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	const operationID = "dc6d7434-6948-4e16-bd32-57c644fa67cb"
	const token = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	plan := network.SharedLANPlan{
		Device:           network.UplinkDevice{Interface: "enp0s8", MAC: "52:54:00:bb:06:81", Index: 2, MTU: 1500},
		PortGroup:        network.UplinkVLAN{VLAN: 3810, Generation: strings.Repeat("a", 64)},
		ManagementDevice: "bbh-mgmt", Method: "dhcp", LinkUp: true, Revision: strings.Repeat("b", 64),
		Addresses: []netip.Prefix{netip.MustParsePrefix("192.0.2.15/24")}, Gateway: netip.MustParseAddr("192.0.2.2"),
	}
	finalize := func(status string) func(context.Context, string, struct{}) (network.SharedLANState, error) {
		return func(_ context.Context, id string, _ struct{}) (network.SharedLANState, error) {
			return network.SharedLANState{Status: status, ID: id, Plan: &plan}, nil
		}
	}
	handler, err := Handler(token, agentID, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{SharedLAN: SharedLANOperations{
		Status: func(_ context.Context, _ string, _ struct{}) (network.SharedLANState, error) {
			return network.SharedLANState{Status: "pending", ID: operationID, Plan: &plan, SecondsRemaining: 90}, nil
		},
		Preview: func(_ context.Context, _ string, _ uint16) (network.SharedLANPlan, error) { return plan, nil },
		Apply: func(_ context.Context, _ string, _ SharedLANApply) (network.SharedLANState, error) {
			return network.SharedLANState{Status: "pending", ID: operationID, Plan: &plan}, nil
		},
		Confirm: func(ctx context.Context, id string, request sharedLANConfirm) (network.SharedLANState, error) {
			if request.peer != netip.MustParseAddr("192.0.2.50") || request.destination.IsValid() {
				return network.SharedLANState{}, ErrProtocol
			}
			return finalize("confirmed")(ctx, id, struct{}{})
		},
		Rollback: finalize("rolled_back"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	server, trust, cert := startTestAgentTLS(t, handler, true)
	client, err := NewClient(server.URL, token, trust, cert)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	withoutCert, err := NewClient(server.URL, token, trust, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer withoutCert.Close()
	if _, err := withoutCert.ConfirmSharedLAN(t.Context(), agentID, operationID, netip.MustParseAddr("192.0.2.50")); err == nil {
		t.Fatal("confirmation accepted a bearer token without the management certificate")
	}
	if _, err := client.PlanSharedLAN(t.Context(), agentID, 3811); !errors.Is(err, ErrProtocol) {
		t.Fatalf("preview accepted a different VLAN: %v", err)
	}
	if observed, err := client.SharedLANStatus(t.Context(), agentID); err != nil || observed.ID != operationID ||
		observed.SecondsRemaining != 90 {
		t.Fatalf("unexpected status %+v: %v", observed, err)
	}
	if _, err := client.ApplySharedLAN(t.Context(), agentID, SharedLANApply{VLAN: 3810, Revision: strings.Repeat("c", 64)}); !errors.Is(err, ErrProtocol) {
		t.Fatalf("apply accepted a different revision: %v", err)
	}
	if _, err := client.ApplySharedLAN(t.Context(), agentID, SharedLANApply{VLAN: 3810, Revision: plan.Revision}); err != nil {
		t.Fatal(err)
	}
	var failure VMError
	if _, err := client.ConfirmSharedLAN(t.Context(), agentID, operationID, netip.Addr{}); !errors.As(err, &failure) || failure.Code != "shared_lan_path_unverified" {
		t.Fatalf("loopback confirmation did not require a browser peer: %v", err)
	}
	if _, err := client.ConfirmSharedLAN(t.Context(), agentID, operationID, netip.MustParseAddr("192.0.2.50")); err != nil {
		t.Fatal(err)
	}
	if _, err := client.RollbackSharedLAN(t.Context(), agentID, operationID); err != nil {
		t.Fatal(err)
	}
}

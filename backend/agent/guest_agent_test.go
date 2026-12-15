package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"testing"

	"virtualization-platform/compute-engine"
)

func TestVMGuestAgentRequiresHostAndVMIdentity(t *testing.T) {
	host, vm := compute.NewID(), compute.NewID()
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{27}, 32))
	handler, err := Handler(token, host, nil, nil, nil, nil, nil, nil, nil, nil,
		NativeOperations{VMGuestAgent: func(_ context.Context, id string, _ struct{}) (compute.GuestAgentReport, error) {
			if id != vm {
				return compute.GuestAgentReport{}, VMError{"vm_not_found"}
			}
			return compute.GuestAgentReport{VMID: vm, State: compute.GuestAgentResponsive,
				AddressesKnown: true, Addresses: []string{"192.0.2.15/24"}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	server, trust, identity := startTestAgent(t, handler)
	client, err := NewClient(server.URL, token, trust, identity)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	report, err := client.VMGuestAgent(t.Context(), host, vm)
	if err != nil || !report.Valid(vm) || report.State != compute.GuestAgentResponsive ||
		len(report.Addresses) != 1 || report.Addresses[0] != "192.0.2.15/24" {
		t.Fatalf("guest-agent report did not survive mTLS: %+v, %v", report, err)
	}
	var failure VMError
	if _, err := client.VMGuestAgent(t.Context(), compute.NewID(), vm); !errors.As(err, &failure) || failure.Code != "host_identity" {
		t.Fatalf("a different host identity was accepted: %v", err)
	}
	if _, err := client.VMGuestAgent(t.Context(), host, compute.NewID()); !errors.As(err, &failure) || failure.Code != "vm_not_found" {
		t.Fatalf("a different VM identity was accepted: %v", err)
	}
	withoutIdentity, err := NewClient(server.URL, token, trust, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer withoutIdentity.Close()
	if _, err := withoutIdentity.VMGuestAgent(t.Context(), host, vm); err == nil {
		t.Fatal("a token alone granted access to guest-agent addresses")
	}
}

func TestDockerAgentIdentity(t *testing.T) {
	host, vm := compute.NewID(), compute.NewID()
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{25}, 32))
	handler, err := Handler(token, host, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{Docker: func(_ context.Context, id string, r compute.DockerRequest) (compute.DockerResult, error) {
		if id != vm || r.Action != "list" {
			return compute.DockerResult{}, VMError{"vm_not_found"}
		}
		return compute.DockerResult{Containers: []compute.DockerContainer{{Names: "web"}}}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	server, trust, identity := startTestAgent(t, handler)
	client, err := NewClient(server.URL, token, trust, identity)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	r := compute.DockerRequest{Action: "list"}
	result, err := client.Docker(t.Context(), host, vm, r)
	if err != nil || len(result.Containers) != 1 || result.Containers[0].Names != "web" {
		t.Fatal(result, err)
	}
	if _, err := client.Docker(t.Context(), compute.NewID(), vm, r); err == nil {
		t.Fatal("wrong host")
	}
	if _, err := client.Docker(t.Context(), host, compute.NewID(), r); err == nil {
		t.Fatal("wrong VM")
	}
	if _, err := client.Docker(t.Context(), host, vm, compute.DockerRequest{Action: "exec"}); err == nil {
		t.Fatal("arbitrary command")
	}
}

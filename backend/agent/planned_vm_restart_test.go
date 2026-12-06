package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

func TestPlannedVMRestartTransportBindsVMAndController(t *testing.T) {
	node, vm := compute.NewID(), compute.NewID()
	plan := cluster.PlannedVMRestart{Revision: strings.Repeat("a", 64), NextRevision: strings.Repeat("b", 64),
		Handoff: cluster.Handoff{ID: compute.NewID(), Previous: cluster.Claim{
			VM: cluster.VM{ClusterID: compute.NewID(), ID: vm}, Generation: 1,
			Owner: cluster.NodeBoot{NodeID: node, BootID: compute.NewID()},
		}, Destination: cluster.NodeBoot{NodeID: node, BootID: compute.NewID()}}}
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{27}, 32))
	input := PowerInput{OperationID: compute.NewID(), Action: compute.PowerStart}
	var adopted atomic.Bool
	handler, err := Handler(token, node, func(context.Context) (Snapshot, error) { return Snapshot{}, nil },
		nil, nil, nil, nil, nil, nil, nil, NativeOperations{
			InspectPlannedVMRestart: func(_ context.Context, id string, requested PowerInput) (*cluster.PlannedVMRestart, error) {
				if input != requested {
					return nil, VMError{"invalid_vm_power"}
				}
				if id != vm || adopted.Load() {
					return nil, nil
				}
				return &plan, nil
			},
			AdoptPlannedVMRestart: func(_ context.Context, received cluster.PlannedVMRestart) error {
				if received != plan {
					return cluster.ErrOwnershipConflict
				}
				adopted.Store(true)
				return nil
			},
			PowerVM: func(_ context.Context, id string, input PowerInput) (VMResult, error) {
				if id != vm || input.Action != compute.PowerStart || !adopted.Load() {
					return VMResult{}, VMError{"vm_ownership_unconfirmed"}
				}
				return VMResult{ID: id, State: "running"}, nil
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	server, trust, cert := startTestAgent(t, handler)
	client, err := NewClient(server.URL, token, trust, cert)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	withoutController := httptest.NewRequest("PUT", "https://agent"+plannedVMRestartPath+vm+"/restart-review", strings.NewReader("{}"))
	withoutController.Header.Set("Authorization", "Bearer "+token)
	withoutController.Header.Set("Content-Type", "application/json")
	withoutController.Header.Set("X-BBHyper-Agent-ID", node)
	denied := httptest.NewRecorder()
	handler.ServeHTTP(denied, withoutController)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("the agent accepted a restart review without controller mTLS: HTTP %d", denied.Code)
	}
	ctx := t.Context()
	review, err := client.InspectPlannedVMRestart(ctx, node, vm, input)
	if err != nil || review == nil || *review != plan {
		t.Fatalf("the mTLS controller did not receive the exact restart plan: %+v, %v", review, err)
	}
	var response cluster.PlannedVMRestart
	if err := client.jsonOperation(ctx, node, plannedVMRestartPath+compute.NewID()+"/restart-adopt", plan, &response); err == nil || adopted.Load() {
		t.Fatalf("a different VM could adopt the plan: %v", err)
	}
	old := plan
	old.NextRevision = strings.Repeat("c", 64)
	var vmErr VMError
	if err := client.AdoptPlannedVMRestart(ctx, node, old); !errors.As(err, &vmErr) || vmErr.Code != "vm_ownership_conflict" {
		t.Fatalf("a changed plan could be adopted: %v", err)
	}
	if _, err := client.PowerVM(ctx, node, vm, input); !errors.As(err, &vmErr) || vmErr.Code != "vm_ownership_unconfirmed" {
		t.Fatalf("the normal start path did not await ownership: %v", err)
	}
	if err := client.AdoptPlannedVMRestart(ctx, node, plan); err != nil {
		t.Fatal(err)
	}
	if result, err := client.PowerVM(ctx, node, vm, input); err != nil || result.State != "running" {
		t.Fatalf("the normal start path did not continue after adoption: %+v, %v", result, err)
	}
	if review, err := client.InspectPlannedVMRestart(ctx, node, vm, input); err != nil || review != nil {
		t.Fatalf("a current owner was unnecessarily proposed for handoff: %+v, %v", review, err)
	}
}

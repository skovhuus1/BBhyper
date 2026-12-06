package inventory

import (
	"context"
	"errors"
	"strings"
	"testing"

	"virtualization-platform/backend/agent"
)

func TestEvaluateEvacuationWorkloads(t *testing.T) {
	revision := strings.Repeat("a", 64)
	resources := []agent.Resource{
		{Kind: "host", Name: "Source"},
		{Kind: "storage", Name: "Local storage"},
		{Kind: "vm", ExternalID: "live", Name: "Gamma", Status: "running", ConfigurationRevision: revision},
		{Kind: "vm", ExternalID: "blocked", Name: "Alpha", Status: "running", ConfigurationRevision: revision},
		{Kind: "vm", ExternalID: "unregistered", Name: "Eta", Status: "running", ConfigurationRevision: revision},
		{Kind: "vm", ExternalID: "sleeping", Name: "Beta", Status: "suspended", ConfigurationRevision: revision},
		{Kind: "vm", ExternalID: "missing", Name: "Epsilon", Status: "running"},
		{Kind: "vm", ExternalID: "failed", Name: "Delta", Status: "crashed"},
		{Kind: "vm", ExternalID: "idle", Name: "Offline VM", Status: "stopped"},
		{Kind: "container", ExternalID: "web", Name: "Zeta", Status: "running"},
		{Kind: "container", ExternalID: "offline", Name: "Offline container", Status: "stopped"},
	}
	preview, err := evaluateEvacuationWorkloads(t.Context(), resources,
		func(_ context.Context, vm agent.Resource) (LiveMigrationDestinationView, error) {
			switch vm.ExternalID {
			case "live":
				return LiveMigrationDestinationView{Destinations: []LiveMigrationDestination{
					{ID: "compatible", Name: "Compute 2", Status: "cluster_confirmed"},
					{ID: "maintenance", Name: "Compute 3", Status: "host_placement_paused"},
				}}, nil
			case "blocked":
				return LiveMigrationDestinationView{Destinations: []LiveMigrationDestination{
					{ID: "offline", Name: "Compute 4", Status: "host_unreachable"},
				}}, nil
			case "unregistered":
				return LiveMigrationDestinationView{SourceIssue: "vm_ownership_unregistered"}, nil
			default:
				t.Errorf("a workload that cannot live migrate reached the migration view: %+v", vm)
				return LiveMigrationDestinationView{}, nil
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"evacuation_no_destination", "evacuation_vm_paused", "evacuation_vm_state_unconfirmed",
		"vm_definition_unavailable", "vm_ownership_unregistered", "evacuation_candidates", "evacuation_container_active"}
	if preview.Idle != 2 || len(preview.Workloads) != len(want) {
		t.Fatalf("the plan included inactive resources or missed a blocker: %+v", preview)
	}
	for i, status := range want {
		if got := preview.Workloads[i]; got.Status != status {
			t.Errorf("workload %s status = %s, want %s", got.Name, got.Status, status)
		}
	}
	live := preview.Workloads[5]
	if len(live.Destinations) != 2 || live.Destinations[0].ID != "compatible" || live.Destinations[1].Status != "host_placement_paused" {
		t.Fatalf("the plan lost a candidate or excluded-host reason: %+v", live)
	}
}

func TestEvacuationPreviewDoesNotTreatProbeFailureAsEmptyHost(t *testing.T) {
	lost := errors.New("quorum read was interrupted")
	preview, err := evaluateEvacuationWorkloads(t.Context(), []agent.Resource{
		{Kind: "vm", ExternalID: "live", Status: "running", ConfigurationRevision: strings.Repeat("a", 64)},
	}, func(context.Context, agent.Resource) (LiveMigrationDestinationView, error) {
		return LiveMigrationDestinationView{}, lost
	})
	if !errors.Is(err, lost) || preview.Workloads != nil {
		t.Fatalf("an incomplete plan was returned as valid: %+v, %v", preview, err)
	}
}
func TestEvacuationPreviewRevisionBindsTheVMDefinition(t *testing.T) {
	makePlan := func(definition string) HostEvacuationPreview {
		t.Helper()
		preview := HostEvacuationPreview{Workloads: []EvacuationWorkload{{
			ID: "vm", Name: "Guest", Kind: "vm", Status: "evacuation_candidates", revision: definition,
			Destinations: []LiveMigrationDestination{
				{ID: "host-b", Status: "cluster_confirmed"},
				{ID: "host-paused", Status: "host_placement_paused"},
				{ID: "host-a", Status: "cluster_confirmed"},
			},
		}}}
		preview.bindPlan()
		return preview
	}
	revision := strings.Repeat("a", 64)
	first := makePlan(revision)
	if first.Revision == "" || first.Revision != makePlan(revision).Revision || first.Revision == makePlan(strings.Repeat("b", 64)).Revision {
		t.Fatal("review revision does not bind the exact VM definition")
	}
	if len(first.Plan) != 1 || len(first.Plan[0].Destinations) != 2 || first.Plan[0].Destinations[0] != "host-a" ||
		first.Plan[0].Destinations[1] != "host-b" {
		t.Fatalf("plan contains unreviewed destinations: %+v", first.Plan)
	}
}

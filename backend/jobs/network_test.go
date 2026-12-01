package jobs

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
)

func TestPortGroupPreviewBindsChangeToActorAndHost(t *testing.T) {
	vault, err := secrets.New(bytes.Repeat([]byte{27}, 32))
	if err != nil {
		t.Fatal(err)
	}
	service := Service{vault: vault}
	actor := auth.User{ID: compute.NewID(), OrganizationID: compute.NewID()}
	host, id := compute.NewID(), compute.NewID()
	plan := agent.PortGroupPlan{PortGroup: network.PortGroup{VLAN: 203, Name: "Internal"}, Switch: network.Switch}
	preview, err := service.IssuePortGroupPreview(actor, host, id, plan)
	if err != nil || !service.validPortGroupPreview(actor, host, id, preview) {
		t.Fatalf("the issued preview was rejected: %v", err)
	}
	if service.validPortGroupPreview(actor, compute.NewID(), id, preview) ||
		service.validPortGroupPreview(actor, host, compute.NewID(), preview) {
		t.Fatal("a different host or operation reused the preview")
	}
	otherActor := actor
	otherActor.ID = compute.NewID()
	if service.validPortGroupPreview(otherActor, host, id, preview) {
		t.Fatal("a different actor reused the preview")
	}
	changed := preview
	changed.Name = "Different"
	if service.validPortGroupPreview(actor, host, id, changed) {
		t.Fatal("the preview allowed an edited plan")
	}
	body, err := json.Marshal(previewReceipt{Plan: plan, ExpiresAt: time.Now().Add(-time.Minute).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	outdated, err := vault.Seal(previewScope(actor, host, id), body)
	if err != nil {
		t.Fatal(err)
	}
	preview.Token = base64.RawURLEncoding.EncodeToString(outdated)
	if service.validPortGroupPreview(actor, host, id, preview) {
		t.Fatal("an expired preview was accepted")
	}
}

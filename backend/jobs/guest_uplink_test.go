package jobs

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
)

func TestGuestUplinkPreviewBindsPortAndVLAN(t *testing.T) {
	vault, err := secrets.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{vault: vault}
	actor := auth.User{OrganizationID: compute.NewID(), ID: compute.NewID()}
	host, id := compute.NewID(), compute.NewID()
	plan := network.UplinkPlan{
		Device: network.UplinkDevice{Interface: "eth1", MAC: "02:11:22:33:44:55", Index: 3, MTU: 1500},
		After: &network.UplinkBinding{Operation: id, Groups: []network.UplinkVLAN{
			{VLAN: 205, Generation: network.GroupRevision(compute.NewID())},
		}},
	}
	preview, err := s.IssueGuestUplinkPreview(actor, host, id, plan)
	if err != nil || !s.validGuestUplinkPreview(actor, host, id, preview) {
		t.Fatalf("valid preview rejected: %v", err)
	}
	otherActor := actor
	otherActor.ID = compute.NewID()
	changed := preview
	changed.Device.Interface = "eth2"
	if s.validGuestUplinkPreview(otherActor, host, id, preview) ||
		s.validGuestUplinkPreview(actor, compute.NewID(), id, preview) ||
		s.validGuestUplinkPreview(actor, host, compute.NewID(), preview) ||
		s.validGuestUplinkPreview(actor, host, id, changed) {
		t.Fatal("the preview was accepted for another actor, host, job or port")
	}
	changed = preview
	changed.After = &network.UplinkBinding{Operation: id, Groups: []network.UplinkVLAN{
		{VLAN: 206, Generation: plan.After.Groups[0].Generation},
	}}
	if s.validGuestUplinkPreview(actor, host, id, changed) {
		t.Fatal("the preview was accepted with a different VLAN")
	}
	body, err := json.Marshal(guestUplinkReceipt{Plan: plan, ExpiresAt: time.Now().Add(-time.Minute).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := vault.Seal(guestUplinkPreviewScope(actor, host, id), body)
	if err != nil {
		t.Fatal(err)
	}
	preview.Token = base64.RawURLEncoding.EncodeToString(sealed)
	if s.validGuestUplinkPreview(actor, host, id, preview) {
		t.Fatal("expired preview accepted")
	}
}

package network

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
)

func TestLegacyPortGroupAndRemovalReceipt(t *testing.T) {
	dir := t.TempDir()
	const vlan = 203
	old := PortGroup{VLAN: vlan, Name: "Existing VLAN"}
	body, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(groupPath(dir, vlan), body, 0644); err != nil {
		t.Fatal(err)
	}
	legacy, err := ReadGroupRecord(dir, vlan)
	if err != nil || legacy.Generation == "" || legacy.Generation != legacy.Revision {
		t.Fatalf("read a legacy group: %v, %v", legacy, err)
	}
	if err := CheckVMGroup(dir, vlan, ""); err != nil {
		t.Fatal(err)
	}
	removed := GroupRecord{PortGroup: legacy.PortGroup, Revision: GroupRevision("removed"), Removed: true}
	body, err = json.Marshal(removed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(removedGroupPath(dir, vlan), body, 0644); err != nil {
		t.Fatal(err)
	}
	if current, err := ReadGroupRecord(dir, vlan); err != nil || current != legacy {
		t.Fatalf("a receipt staged before removal hid a live group: %v, %v", current, err)
	}
	if err := PublishGroupRecord(dir, removed, true); err != nil {
		t.Fatal(err)
	}
	groups, err := Groups(dir)
	if err != nil || len(groups) != 1 || groups[0].VLAN != 1 {
		t.Fatalf("removed group is visible in inventory: %v, %v", groups, err)
	}
	if err := Define(dir, old); err != nil {
		t.Fatal(err)
	}
	newGroup, err := Group(dir, vlan)
	if err != nil || newGroup.Generation == legacy.Generation {
		t.Fatalf("recreated group reused its old identity: %v, %v", newGroup, err)
	}
	for _, generation := range []string{"", legacy.Generation} {
		if err := CheckVMGroup(dir, vlan, generation); !errors.Is(err, ErrGroupChanged) {
			t.Fatalf("old VM request can attach to the recreated group: %v", err)
		}
	}
	if err := CheckVMGroup(dir, vlan, newGroup.Generation); err != nil {
		t.Fatal(err)
	}
}

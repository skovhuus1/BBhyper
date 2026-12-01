package container

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"virtualization-platform/compute-engine"
)

func TestContainerPrivilegeAndDeleteRequireExplicitConfirmation(t *testing.T) {
	id := compute.NewID()
	request := Request{Action: Create, Name: "Debian container", Template: "debian-13"}
	if !request.Valid(id) {
		t.Fatal("an unprivileged container should be the default")
	}
	request.Privileged = true
	if request.Valid(id) {
		t.Fatal("privileged creation was accepted without confirmation")
	}
	request.Confirmed = true
	if !request.Valid(id) {
		t.Fatal("confirmed privileged creation should be valid")
	}
	request.Template = "../not-a-template"
	if request.Valid(id) {
		t.Fatal("an archive path was accepted outside the template catalog")
	}
	if (Request{Action: Delete, Name: request.Name}).Valid(id) {
		t.Fatal("permanent deletion was accepted without confirmation")
	}
}

func TestSubordinatePoolIsExclusiveAndSlotsDoNotOverlap(t *testing.T) {
	config := fmt.Sprintf("root:100000:65536\nroot:%d:%d\n", poolStart, slots*slotSize)
	if found, err := hasPool(config); !found || err != nil {
		t.Fatalf("exclusive pool: %v, %v", found, err)
	}
	for _, conflict := range []string{
		fmt.Sprintf("other:%d:1\n", poolStart),
		fmt.Sprintf("other:%d:1\n", poolEnd),
		fmt.Sprintf("root:%d:%d\n", poolStart, slots*slotSize),
	} {
		if _, err := hasPool(config + conflict); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("overlapping mapping was accepted: %s (%v)", conflict, err)
		}
	}
	for slot := 0; slot < slots-1; slot++ {
		current, next := Definition{Slot: slot}, Definition{Slot: slot + 1}
		if next.rangeStart()-current.rangeStart() != slotSize {
			t.Fatalf("identity ranges overlap at slot %d", slot)
		}
	}
	d := Definition{ID: compute.NewID(), Slot: 0}
	if content := d.configuration(); !strings.Contains(content, "lxc.idmap = u 0 16777216 65536") ||
		!strings.Contains(content, "lxc.idmap = g 0 16777216 65536") ||
		!strings.Contains(content, "lxc.net.0.type = empty") {
		t.Fatalf("unexpected default isolation configuration: %s", content)
	}
	d.Privileged = true
	if strings.Contains(d.configuration(), "lxc.idmap") {
		t.Fatal("privileged container unexpectedly has a subordinate mapping")
	}
}

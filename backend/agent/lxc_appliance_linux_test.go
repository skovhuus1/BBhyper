package agent

import (
	"os"
	"testing"

	"virtualization-platform/container-engine"
)

func TestManagedLXCInventoryOnLinux(t *testing.T) {
	id := os.Getenv("BBHYPER_TEST_MANAGED_LXC")
	if id == "" {
		t.Skip("requires a disposable host with managed and external LXC fixtures")
	}
	if !ValidID(id) {
		t.Fatal("invalid fixture UUID")
	}
	observed := readLXC(t.Context(), "lxc-fixture", readMetricClock())
	if !observed.runtime.Available {
		t.Fatal("the LXC inventory was unavailable")
	}
	var managed, external bool
	for _, row := range observed.resources {
		switch row.ExternalID {
		case container.InventoryPrefix + id:
			managed = row.ContainerManaged && !row.ContainerPrivileged &&
				row.Name == "LXC source" && row.Status == "running" && row.Metrics != nil
		case id:
			external = !row.ContainerManaged && row.Status == "stopped"
		}
	}
	if !managed || !external {
		t.Fatalf("managed or external fixture was missing or combined: managed=%v external=%v, resources=%+v", managed, external, observed.resources)
	}
}

package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestVirtualHostHardware(t *testing.T) {
	node := os.Getenv("BBHYPER_VIRTUAL_NODE")
	if node == "" {
		t.Skip("requires disposable NVMe guest")
	}
	if node != "BBHLAB-A" && node != "BBHLAB-B" || metricFile("/sys/class/dmi/id/product_serial") != node {
		t.Fatal("wrong hardware fixture")
	}
	disks, err := readDisks(t.Context())
	if err != nil || len(disks) != 2 {
		t.Fatalf("inventory %+v %v", disks, err)
	}
	before := map[string]PhysicalDiskCounters{}
	for _, d := range disks {
		fmt.Printf("BBH_DISK %+v\n", d)
		if !strings.HasPrefix(d.Serial, node+"-") || !strings.Contains(d.Model, "QEMU") || d.SMART == nil || !*d.SMART || len(d.Arrays) != 1 || d.Arrays[0] != "/dev/md0" || !strings.HasPrefix(d.Path, "pci-") {
			t.Fatal("disk identity or health")
		}
		c, ok := readPhysicalDiskCounters(d)
		if !ok {
			t.Fatal("missing counters")
		}
		before[d.ID] = c
	}
	if disks[0].Path == disks[1].Path || len(before) != 2 {
		t.Fatal("merged devices")
	}
	for _, phase := range []string{"before", "after", "recovered"} {
		fmt.Println("BBH_READY_" + phase)
		for metricFile("/run/"+phase) != "go" {
			time.Sleep(50 * time.Millisecond)
		}
		hw := readHostHardware(t.Context(), metricClock{})
		if hw == nil || hw.Serial != node || len(hw.RAID) != 1 {
			t.Fatalf("hardware %+v", hw)
		}
		b, _ := json.Marshal(hw)
		fmt.Printf("BBH_READING %s %s\n", phase, b)
		if phase == "before" {
			for _, d := range disks {
				c, ok := readPhysicalDiskCounters(d)
				old := before[d.ID]
				if !ok || c.Source != old.Source || c.WriteOperations <= old.WriteOperations || c.WriteBytes-old.WriteBytes < 4194304 {
					t.Fatalf("no activity %+v -> %+v", old, c)
				}
			}
		}
	}
}

package compute

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPCIRequiresExactReservation(t *testing.T) {
	dir := t.TempDir()
	d := Definition{ID: NewID()}
	path := filepath.Join(dir, d.ID+".json")
	set := func(v string) {
		if err := os.WriteFile(path, []byte(v), 0644); err != nil {
			t.Fatal(err)
		}
	}
	set(`{"kind":"vf","device":"0000:01:0a.1","group":8}`)
	if _, err := pciArguments(d, dir, ""); err == nil {
		t.Fatal("missing lease")
	}
	if _, err := pciArguments(d, dir, "11"); err == nil {
		t.Fatal("wrong lease")
	}
	if a, err := pciArguments(d, dir, "8"); err != nil || a[1] != "vfio-pci,id=bbh-assigned,host=0000:01:0a.1" {
		t.Fatal(a, err)
	}
	set(`{"kind":"gpu","device":"0000:01:0a.1,romfile=/etc/passwd","group":8}`)
	if _, err := pciArguments(d, dir, "8"); err == nil {
		t.Fatal("invalid BDF")
	}
	dev := NewID()
	set(`{"kind":"vgpu","device":"` + dev + `","group":8}`)
	if a, err := pciArguments(d, dir, "8"); err != nil || a[1] != "vfio-pci,id=bbh-assigned,sysfsdev=/sys/bus/mdev/devices/"+dev {
		t.Fatal(a, err)
	}
	d.Version = ClusterVersion
	if _, err := pciArguments(d, dir, "8"); err == nil {
		t.Fatal("clustered passthrough")
	}
}

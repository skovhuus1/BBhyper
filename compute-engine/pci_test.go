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

func TestObservePCI(t *testing.T) {
	dir, id := t.TempDir(), NewID()
	if observePCI(dir, id).Kind != "none" || observePCI(dir, "../invalid").Kind != "unknown" {
		t.Fatal("missing or invalid reservation")
	}
	for _, tc := range []struct{ record, kind string }{
		{`{"kind":"gpu","group":0,"device":"0000:01:00.0","vendor":"0xabcd"}`, "gpu"},
		{`{"kind":"vf","group":2,"device":"0000:03:00.1"}`, "vf"},
		{`{"kind":"vgpu","group":3,"device":"` + NewID() + `"}`, "vgpu"},
		{`{"kind":"vgpu","group":3,"device":"invalid"}`, "unknown"},
		{`{"kind":"gpu","device":"0000:01:00.0"}`, "unknown"},
		{`{"kind":"none"}`, "unknown"},
		{`{`, "unknown"},
	} {
		if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(tc.record), 0644); err != nil {
			t.Fatal(err)
		}
		got := observePCI(dir, id)
		if !got.Valid() || got.Kind != tc.kind {
			t.Fatalf("%s: %+v", tc.record, got)
		}
	}
}

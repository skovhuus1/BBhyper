package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSMARTRequiresExplicitHealth(t *testing.T) {
	passed, failed := true, false
	for _, test := range []struct {
		name   string
		input  string
		status *bool
	}{
		{"passed", `{"smart_status":{"passed":true}}`, &passed},
		{"failed", `{"smartctl":{"exit_status":8},"smart_status":{"passed":false}}`, &failed},
		{"unsupported", `{"smartctl":{"exit_status":2},"product":"Fixture"}`, nil},
		{"standby", `{"smartctl":{"exit_status":3},"power_mode":"STANDBY"}`, nil},
		{"invalid", `{"smart_status":`, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			disk := Disk{Model: "Kernel model", Serial: "Kernel serial"}
			applySMARTReport([]byte(test.input), &disk)
			if (test.status == nil) != (disk.SMART == nil) || (test.status != nil && *test.status != *disk.SMART) {
				t.Fatalf("unexpected SMART report: %+v", disk)
			}
			if disk.Model != "Kernel model" || disk.Serial != "Kernel serial" {
				t.Fatalf("SMART probe erased known identity: %+v", disk)
			}
		})
	}
}

func TestEnclosureSerialMatch(t *testing.T) {
	root := t.TempDir()
	write := func(bay, serial, status string) {
		dir := filepath.Join(root, "box", bay)
		if err := os.MkdirAll(filepath.Join(dir, "device"), 0700); err != nil {
			t.Fatal(err)
		}
		for name, data := range map[string][]byte{"slot": []byte(bay), "status": []byte(status), "device/vpd_pg80": append([]byte{0, 0x80, 0, byte(len(serial))}, serial...)} {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	write("1", "drive-a", "critical")
	write("2", "drive-b", "OK")
	write("3", "drive-c", "unknown")
	write("4", "drive-d", "OK")
	write("5", "drive-d", "critical")
	disks := []Disk{{Serial: "drive-b"}, {Serial: "drive-a"}, {Serial: "drive-c"}, {Serial: "drive-d"}, {Serial: "drive-e"}}
	matchEnclosures(root, disks)
	if disks[0].Slot != "box / 2" || disks[0].SlotFault == nil || *disks[0].SlotFault || disks[1].Slot != "box / 1" || disks[1].SlotFault == nil || !*disks[1].SlotFault || disks[2].SlotFault != nil || disks[3].Slot != "" || disks[4].Slot != "" {
		t.Fatal(disks)
	}
	duplicates := []Disk{{Serial: "drive-a"}, {Serial: "drive-a"}}
	matchEnclosures(root, duplicates)
	if duplicates[0].Slot != "" || duplicates[1].Slot != "" {
		t.Fatal(duplicates)
	}
}

func TestDirectBayWithoutSerial(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "device")
	bay := filepath.Join(dir, "enclosure_device:0")
	if err := os.MkdirAll(bay, 0700); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"slot": "7", "status": "critical"} {
		if err := os.WriteFile(filepath.Join(bay, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	slot, fault := enclosureSlot(filepath.Dir(dir))
	if slot != "device / 7" || fault == nil || !*fault {
		t.Fatal(slot, fault)
	}
	if err := os.Mkdir(filepath.Join(dir, "enclosure_device:1"), 0700); err != nil {
		t.Fatal(err)
	}
	if slot, fault := enclosureSlot(filepath.Dir(dir)); slot != "" || fault != nil {
		t.Fatal("ambiguous slot")
	}
}

func TestDiskReplacementDuringScan(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "sda"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sda", "diskseq"), []byte("11\n"), 0600); err != nil {
		t.Fatal(err)
	}
	disks := []Disk{{ID: "old", blockSequences: map[string]string{"sda": "10"}}, {ID: "new", blockSequences: map[string]string{"sda": "11"}}, {ID: "gone", blockSequences: map[string]string{"sdb": "9"}}, {ID: "nvme", blockSequences: map[string]string{"sda": "11", "sdc": "17"}}}
	if got := stableDiskInventory(root, disks); len(got) != 1 || got[0].ID != "new" {
		t.Fatal(got)
	}
	d := Disk{Serial: "original", Model: "original"}
	applySMARTReport([]byte(`{"serial_number":"other","model_name":"other","smart_status":{"passed":true}}`), &d)
	if d.SMART != nil || d.Serial != "original" || d.Model != "original" {
		t.Fatal("mixed identities", d)
	}
	member := func(serial string) Disk {
		d := Disk{Device: "/dev/bus/0", Controller: "/dev/bus/0 (megaraid,1)"}
		applySMARTReport([]byte(`{"serial_number":"`+serial+`","smart_status":{"passed":true}}`), &d)
		return d
	}
	if member("first").ID == member("second").ID || member("first").ID != member("first").ID {
		t.Fatal("RAID identity did not follow replacement")
	}
}

func TestLateSMARTIdentity(t *testing.T) {
	for _, serial := range []string{"diskA", "diskB"} {
		d := Disk{Path: "pci-0000:03:00.0", ID: "temporary"}
		applySMARTReport([]byte(`{"serial_number":"`+serial+`"}`), &d)
		if d.ID != diskKey("block", d.Path+"\x00"+serial) {
			t.Fatal(d)
		}
		d = Disk{Path: "slot", WWN: "known", ID: "stable"}
		applySMARTReport([]byte(`{"serial_number":"`+serial+`"}`), &d)
		if d.ID != "stable" {
			t.Fatal(d)
		}
	}
}

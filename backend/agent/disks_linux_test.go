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

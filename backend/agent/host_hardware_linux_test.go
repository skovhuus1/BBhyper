package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxReliabilitySensors(t *testing.T) {
	root := t.TempDir()
	for file, value := range map[string]string{
		"devices/system/edac/mc/mc0/ce_count": "27", "devices/system/edac/mc/mc0/ue_count": "0",
		"devices/system/edac/mc/mc1/ce_count": "-1", "devices/system/edac/mc/mc1/ue_count": "broken",
		"block/md0/md/level": "raid1", "block/md0/md/degraded": "1",
		"block/md0/md/dev-sda1/state": "faulty,blocked", "block/md0/md/dev-sdb1/state": "in_sync",
		"block/md0/md/dev-sdc1/state": "replacement", "block/md1/md/degraded": "unknown",
	} {
		path := filepath.Join(root, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var h HostHardware
	h.readReliability(root)
	if !h.valid() || len(h.MemoryErrors) != 1 || len(h.RAID) != 1 {
		t.Fatalf("invalid sensor set: %+v", h)
	}
	m, a := h.MemoryErrors[0], h.RAID[0]
	if m.Corrected == nil || *m.Corrected != 27 || m.Uncorrected == nil || *m.Uncorrected != 0 ||
		a.Degraded != 1 || a.Level != "raid1" || len(a.Members) != 2 || !a.Members["sda1"] || a.Members["sdb1"] {
		t.Fatal("lost health indicators")
	}
	h.RAID[0].Degraded = -1
	if h.valid() {
		t.Fatal("negative degradation accepted")
	}
}

func TestLinuxHardwareSensors(t *testing.T) {
	root := t.TempDir()
	var h HostHardware
	h.readSensors(root)
	if len(h.Fans)+len(h.Mains) != 0 || !h.valid() {
		t.Fatal("missing sensors should be optional")
	}
	for path, value := range map[string]string{
		"hwmon/hwmon0/fan1_input": "0", "hwmon/hwmon0/fan1_label": "Chassis",
		"hwmon/hwmon0/fan2_input": "1234", "hwmon/hwmon0/fan2_alarm": "1",
		"hwmon/hwmon0/fan3_input": "2000", "hwmon/hwmon0/fan3_fault": "1",
		"hwmon/hwmon0/fan4_input": "bad", "hwmon/hwmon0/fan5_input": "-1",
		"hwmon/hwmon0/fan6_input": "300", "hwmon/hwmon0/fan6_enable": "0",
		"hwmon/hwmon0/power1_input": "125000000", "hwmon/hwmon0/power1_label": "PSU A", "hwmon/hwmon0/power1_alarm": "1",
		"hwmon/hwmon1/power1_average": "0", "hwmon/hwmon1/power1_alarm": "unknown",
		"hwmon/hwmon1/power1_crit_alarm": "0", "hwmon/hwmon1/power2_input": "-1",
		"power_supply/AC0/health": "Dead", "power_supply/AC0/present": "1",
		"power_supply/AC1/health": "Good", "power_supply/AC1/present": "0",
		"power_supply/AC2/health": "Overheat", "power_supply/AC3/type": "Mains", "power_supply/AC3/health": "Unknown",
		"power_supply/AC0/model_name": "PS-750", "power_supply/AC0/serial_number": "s1",
		"power_supply/AC0/type": "Mains", "power_supply/AC0/online": "0",
		"power_supply/AC1/type": "Mains", "power_supply/AC1/online": "1",
		"power_supply/AC2/type": "Mains", "power_supply/AC2/online": "unknown",
		"power_supply/BAT/type": "Battery", "power_supply/BAT/online": "1",
	} {
		file := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h.readSensors(root)
	data, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	var got HostHardware
	if err := json.Unmarshal(data, &got); err != nil || !got.valid() || len(got.Fans) != 3 || len(got.Mains) != 2 {
		t.Fatalf("invalid sensor inventory: %s (%v)", data, err)
	}
	if len(got.Supplies) != 3 || got.Supplies[0].Serial != "s1" || got.Supplies[0].Failure() == nil || !*got.Supplies[0].Failure() || got.Supplies[1].Failure() != nil || got.Supplies[2].Health != "Overheat" {
		t.Fatal(got.Supplies)
	}
	if len(got.Power) != 3 || got.Mains[0].Model != "PS-750" || got.Mains[0].Serial != "s1" {
		t.Fatal(got)
	}
	first, second, crit := got.Power[0], got.Power[1], got.Power[2]
	if first.Label != "PSU A" || first.Microwatts == nil || *first.Microwatts != 125000000 || first.Alarm == nil || !*first.Alarm || second.Microwatts == nil || *second.Microwatts != 0 || second.Alarm != nil || crit.Alarm == nil || *crit.Alarm || first.Name == second.Name {
		t.Fatal(got.Power)
	}
	a, b, c := got.Fans[0], got.Fans[1], got.Fans[2]
	if a.Name != "hwmon0/fan1 · Chassis" || a.RPM == nil || *a.RPM != 0 || a.Alarm ||
		b.RPM == nil || *b.RPM != 1234 || !b.Alarm || !c.Fault || c.RPM != nil ||
		got.Mains[0].Online || !got.Mains[1].Online {
		t.Fatalf("wrong readings: %s", data)
	}
	got.Fans[2].RPM = b.RPM
	if got.valid() {
		t.Fatal("faulty sensor reading trusted")
	}
	got.Fans = make([]FanReading, maxHardwareReadings+1)
	for i := range got.Fans {
		got.Fans[i] = a
	}
	if got.valid() {
		t.Fatal("unbounded sensor list accepted")
	}
}

func TestTemperatureValidityAndIsolation(t *testing.T) {
	root := t.TempDir()
	for path, value := range map[string]string{
		"hwmon0/name": "coretemp", "hwmon0/temp1_input": "61000", "hwmon0/temp1_label": "Package",
		"hwmon0/temp2_input": "130000", "hwmon0/temp2_fault": "1",
		"hwmon0/temp3_input": "141000", "hwmon0/temp3_enable": "0",
		"hwmon1/name": "nvme", "hwmon1/temp1_input": "72000", "hwmon1/temp1_alarm": "1",
		"hwmon2/name": "unknown", "hwmon2/temp1_input": "90000",
		"hwmon0/power1_enable": "0", "hwmon0/power1_input": "123",
	} {
		filename := filepath.Join(root, "hwmon", path)
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var hardware HostHardware
	hardware.readSensors(root)
	if !hardware.valid() || len(hardware.Temperatures) != 3 || hardware.CPUTemperature == nil || *hardware.CPUTemperature != 61 || len(hardware.Power) != 0 {
		t.Fatal(hardware)
	}
	a, b, c := hardware.Temperatures[0], hardware.Temperatures[1], hardware.Temperatures[2]
	if a.Label != "Package" || b.Fault == nil || !*b.Fault || b.MilliCelsius != nil || c.Alarm == nil || !*c.Alarm {
		t.Fatal(hardware)
	}
	hardware.Temperatures[1].MilliCelsius = new(int64(129000))
	if hardware.valid() {
		t.Fatal("faulty channel with a reading")
	}
}

func TestIndependentThermalLimits(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "hwmon", "hwmon4")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	put := func(attr, value string) {
		if err := os.WriteFile(filepath.Join(dir, attr), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("name", "nvme")
	put("temp1_input", "58000")
	put("temp1_max_alarm", "0")
	put("temp1_crit_alarm", "1")
	var h HostHardware
	h.readSensors(root)
	if !h.valid() || len(h.Temperatures) != 3 || h.Temperatures[1].Name != "hwmon4/temp1/crit" || !*h.Temperatures[1].Alarm || *h.Temperatures[2].Alarm {
		t.Fatal(h)
	}
	put("temp1_crit_alarm", "unavailable")
	h = HostHardware{}
	h.readSensors(root)
	if len(h.Temperatures) != 2 || h.Temperatures[1].Name != "hwmon4/temp1/max" {
		t.Fatal(h)
	}
	put("temp1_fault", "1")
	h = HostHardware{}
	h.readSensors(root)
	if len(h.Temperatures) != 1 || h.Temperatures[0].MilliCelsius != nil {
		t.Fatal(h)
	}
}

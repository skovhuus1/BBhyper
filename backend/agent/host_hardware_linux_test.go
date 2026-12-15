package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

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

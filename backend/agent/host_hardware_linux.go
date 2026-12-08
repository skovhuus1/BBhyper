package agent

import (
	"path/filepath"
	"strconv"
	"strings"
)

func readHostHardware(clock metricClock) *HostHardware {
	hardware := HostHardware{
		Model:         readDMI("product_name"),
		Serial:        readDMI("product_serial"),
		UptimeSeconds: clock.micros / 1_000_000,
	}
	if vendor := readDMI("sys_vendor"); vendor != "" && hardware.Model != "" &&
		!strings.Contains(strings.ToLower(hardware.Model), strings.ToLower(vendor)) {
		if model := vendor + " " + hardware.Model; validLabel(model, 160) {
			hardware.Model = model
		}
	}
	hardware.CPUTemperature = readCPUTemperature()
	if hardware == (HostHardware{}) {
		return nil
	}
	return &hardware
}

func readDMI(field string) string {
	value := metricFile(filepath.Join("/sys/class/dmi/id", field))
	switch strings.ToLower(value) {
	case "default string", "not specified", "to be filled by o.e.m.", "none":
		return ""
	}
	if !validLabel(value, 160) {
		return ""
	}
	return value
}

func readCPUTemperature() *float64 {
	drivers, _ := filepath.Glob("/sys/class/hwmon/hwmon*/name")
	var highest *float64
	for _, name := range drivers {
		switch metricFile(name) {
		case "coretemp", "k10temp", "zenpower":
		default:
			continue
		}
		inputs, _ := filepath.Glob(filepath.Join(filepath.Dir(name), "temp*_input"))
		for _, path := range inputs {
			milli, err := strconv.ParseInt(metricFile(path), 10, 64)
			if err != nil || milli < -50_000 || milli > 150_000 {
				continue
			}
			value := float64(milli) / 1000
			if highest == nil || value > *highest {
				highest = &value
			}
		}
	}
	return highest
}

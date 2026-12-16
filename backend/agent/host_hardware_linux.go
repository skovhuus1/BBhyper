package agent

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
)

func readHostHardware(ctx context.Context, clock metricClock) *HostHardware {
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

	hardware.readSensors("/sys/class")
	hardware.readReliability("/sys")
	hardware.readControllers(ctx)
	if hardware.Model == "" && hardware.Serial == "" && hardware.UptimeSeconds == 0 &&
		hardware.CPUTemperature == nil && len(hardware.Temperatures) == 0 && len(hardware.Fans) == 0 && len(hardware.Supplies) == 0 && len(hardware.Mains) == 0 && len(hardware.Power) == 0 &&
		len(hardware.RAID) == 0 && len(hardware.MemoryErrors) == 0 {
		return nil
	}
	return &hardware
}

func (h *HostHardware) readReliability(root string) {
	counter := func(path string) *int64 {
		n, err := strconv.ParseInt(metricFile(path), 10, 64)
		if err != nil || n < 0 || n > 1<<53-1 {
			return nil
		}
		return &n
	}
	controllers, _ := filepath.Glob(filepath.Join(root, "devices/system/edac/mc/mc[0-9]*"))
	for _, dir := range controllers {
		if len(h.MemoryErrors) >= maxHardwareReadings {
			break
		}
		name := filepath.Base(dir)
		if _, err := strconv.ParseUint(strings.TrimPrefix(name, "mc"), 10, 16); err != nil {
			continue
		}
		mc := MemoryErrors{Name: name, Corrected: counter(filepath.Join(dir, "ce_count")), Uncorrected: counter(filepath.Join(dir, "ue_count"))}
		if mc.Corrected != nil || mc.Uncorrected != nil {
			h.MemoryErrors = append(h.MemoryErrors, mc)
		}
	}
	arrays, _ := filepath.Glob(filepath.Join(root, "block/md*/md"))
	for _, dir := range arrays {
		if len(h.RAID) >= maxHardwareReadings {
			break
		}
		name, level := filepath.Base(filepath.Dir(dir)), metricFile(filepath.Join(dir, "level"))
		missing := counter(filepath.Join(dir, "degraded"))
		if !validLabel(name, 64) || !validLabel(level, 64) || missing == nil || *missing > 65535 {
			continue
		}
		array := RAIDReading{Name: name, Level: level, Degraded: *missing, Members: map[string]bool{}}
		states, _ := filepath.Glob(filepath.Join(dir, "dev-*", "state"))
		for _, file := range states {
			if len(array.Members) >= maxHardwareReadings {
				break
			}
			member := strings.TrimPrefix(filepath.Base(filepath.Dir(file)), "dev-")
			if !validLabel(member, 128) {
				continue
			}
			// A missing or transitional state is not a healthy reading.
			state := "," + metricFile(file) + ","
			faulty := strings.Contains(state, ",faulty,")
			if faulty || strings.Contains(state, ",in_sync,") || strings.Contains(state, ",spare,") {
				array.Members[member] = faulty
			}
		}
		h.RAID = append(h.RAID, array)
	}
}

func (h *HostHardware) readSensors(root string) {
	inputs, _ := filepath.Glob(filepath.Join(root, "hwmon", "hwmon*", "fan[0-9]*_input"))
	for _, path := range inputs {
		if len(h.Fans) >= maxHardwareReadings {
			break
		}
		base := strings.TrimSuffix(path, "_input")
		if _, err := strconv.ParseUint(strings.TrimPrefix(filepath.Base(base), "fan"), 10, 16); err != nil {
			continue
		}
		name := filepath.Base(filepath.Dir(path)) + "/" + filepath.Base(base)
		if label := metricFile(base + "_label"); validLabel(label, 80) {
			name += " · " + label
		}
		if !validLabel(name, 128) || metricFile(base+"_enable") == "0" {
			continue
		}
		fan := FanReading{Name: name, Fault: metricFile(base+"_fault") == "1", Alarm: metricFile(base+"_alarm") == "1"}
		if !fan.Fault {
			if rpm := metricNumber(metricFile(path)); rpm != nil && *rpm >= 0 && *rpm <= 1_000_000 {
				fan.RPM = rpm
			}
		}
		if fan.RPM != nil || fan.Fault || fan.Alarm {
			h.Fans = append(h.Fans, fan)
		}
	}
	h.readTemperatures(root)
	h.readPowerSensors(root)
	// Mains reports input availability. Batteries and USB devices have other semantics.
	supplies, _ := filepath.Glob(filepath.Join(root, "power_supply", "*"))
	for _, dir := range supplies {
		if len(h.Mains) >= maxHardwareReadings {
			break
		}
		name := filepath.Base(dir)
		if !validLabel(name, 128) || metricFile(filepath.Join(dir, "type")) != "Mains" {
			continue
		}
		supply := SupplyHealth{Name: name, Model: sensorLabel(filepath.Join(dir, "model_name")), Serial: sensorLabel(filepath.Join(dir, "serial_number")), Health: metricFile(filepath.Join(dir, "health"))}
		if state := metricFile(filepath.Join(dir, "present")); state == "0" || state == "1" {
			supply.Present = new(state == "1")
		}
		if supply.Failure() == nil {
			supply.Health = ""
		}
		if (supply.Present != nil || supply.Health != "") && len(h.Supplies) < maxHardwareReadings {
			h.Supplies = append(h.Supplies, supply)
		}
		if state := metricFile(filepath.Join(dir, "online")); state == "0" || state == "1" {
			h.Mains = append(h.Mains, MainsReading{Name: name, Online: state == "1", Model: supply.Model, Serial: supply.Serial})
		}
	}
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

func (h *HostHardware) readTemperatures(root string) {
	var limits []ThermalSensor
	drivers, _ := filepath.Glob(filepath.Join(root, "hwmon", "hwmon*", "name"))
	seen := map[string]bool{}
	for _, path := range drivers {
		driver := metricFile(path)
		cpu := driver == "coretemp" || driver == "k10temp" || driver == "zenpower"
		// Do not assume unfamiliar ADC readings are millidegrees.
		if !cpu && driver != "nvme" && driver != "drivetemp" {
			continue
		}
		dir := filepath.Dir(path)
		device := filepath.Base(dir)
		if p, err := filepath.EvalSymlinks(filepath.Join(dir, "device")); err == nil {
			device = filepath.Base(p) + "-" + driver
		}
		channels, _ := filepath.Glob(filepath.Join(dir, "temp[0-9]*_*"))
		for _, file := range channels {
			channel, _, _ := strings.Cut(filepath.Base(file), "_")
			if _, err := strconv.ParseUint(strings.TrimPrefix(channel, "temp"), 10, 16); err != nil {
				continue
			}
			name := device + "/" + channel
			base := filepath.Join(dir, channel)
			if seen[name] || !validLabel(name, 128) || metricFile(base+"_enable") == "0" {
				continue
			}
			seen[name] = true
			v := ThermalSensor{Name: name, Label: sensorLabel(base + "_label")}
			fault := metricFile(base + "_fault")
			if fault == "1" || fault == "0" {
				v.Fault = new(fault == "1")
			}
			if alarm := metricFile(base + "_alarm"); alarm == "1" || alarm == "0" {
				v.Alarm = new(alarm == "1")
			}
			// Limit alarms have independent lifetimes. An absent critical
			// alarm must not be resolved by a normal maximum reading.
			if fault == "0" || fault == "" {
				for _, limit := range []string{"emergency", "crit", "lcrit", "max", "min"} {
					key := name + "/" + limit
					if !validLabel(key, 128) || len(limits) >= maxHardwareReadings {
						continue
					}
					state := metricFile(base + "_" + limit + "_alarm")
					if state == "0" || state == "1" {
						limits = append(limits, ThermalSensor{Name: key, Label: v.Label, Alarm: new(state == "1")})
					}
				}
			}
			if milli, err := strconv.ParseInt(metricFile(base+"_input"), 10, 64); (fault == "" || fault == "0") && err == nil && milli >= -50000 && milli <= 150000 {
				v.MilliCelsius = &milli
				celsius := float64(milli) / 1000
				if cpu && (h.CPUTemperature == nil || celsius > *h.CPUTemperature) {
					h.CPUTemperature = &celsius
				}
			}
			if len(h.Temperatures) < maxHardwareReadings && (v.MilliCelsius != nil || v.Fault != nil || v.Alarm != nil) {
				h.Temperatures = append(h.Temperatures, v)
			}
		}
	}
	for _, v := range limits {
		if len(h.Temperatures) >= maxHardwareReadings {
			break
		}
		h.Temperatures = append(h.Temperatures, v)
	}
}

func sensorLabel(path string) string {
	text := metricFile(path)
	if validLabel(text, 128) {
		return text
	}
	return ""
}

func (h *HostHardware) readPowerSensors(root string) {
	// Keep independent alarm channels distinct. An unavailable channel is not
	// a clear signal, and zero output alone never implies a failed supply.
	paths, _ := filepath.Glob(filepath.Join(root, "hwmon", "hwmon*", "power[0-9]*_*"))
	seen := map[string]bool{}
	for _, path := range paths {
		if len(h.Power) >= maxHardwareReadings {
			return
		}
		dir := filepath.Dir(path)
		channel, attr, _ := strings.Cut(filepath.Base(path), "_")
		if _, err := strconv.ParseUint(strings.TrimPrefix(channel, "power"), 10, 16); err != nil {
			continue
		}
		device := filepath.Base(dir)
		if target, err := filepath.EvalSymlinks(filepath.Join(dir, "device")); err == nil {
			device = filepath.Base(target) + "-" + sensorLabel(filepath.Join(dir, "name"))
		}
		base := filepath.Join(dir, channel)
		if metricFile(base+"_enable") == "0" {
			continue
		}
		reading := PowerSensor{Name: device + "/" + channel, Label: sensorLabel(base + "_label")}
		switch attr {
		case "input", "average", "alarm":
			reading.Microwatts = metricNumber(metricFile(base + "_input"))
			if reading.Microwatts == nil {
				reading.Microwatts = metricNumber(metricFile(base + "_average"))
			}
			if reading.Microwatts != nil && *reading.Microwatts > 1<<53-1 {
				reading.Microwatts = nil
			}
		case "crit_alarm", "max_alarm", "cap_alarm":
			reading.Name += "/" + strings.TrimSuffix(attr, "_alarm")
			base += "_" + strings.TrimSuffix(attr, "_alarm")
		default:
			continue
		}
		if seen[reading.Name] || !validLabel(reading.Name, 128) {
			continue
		}
		if state := metricFile(base + "_alarm"); state == "0" || state == "1" {
			reading.Alarm = new(state == "1")
		}
		if reading.Microwatts != nil || reading.Alarm != nil {
			h.Power = append(h.Power, reading)
			seen[reading.Name] = true
		}
	}
}

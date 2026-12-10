package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"virtualization-platform/compute-engine"
	"virtualization-platform/network-engine"
)

const cgroupRoot = "/sys/fs/cgroup"

func readMetricClock() metricClock {
	boot := metricFile("/proc/sys/kernel/random/boot_id")
	fields := strings.Fields(metricFile("/proc/uptime"))
	if !ValidID(boot) || len(fields) == 0 {
		return metricClock{}
	}
	seconds, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(seconds) || seconds <= 0 || seconds >= math.MaxInt64/1e6 {
		return metricClock{}
	}
	return metricClock{bootID: boot, micros: int64(seconds * 1e6)}
}

func hostCounters(clock metricClock, memory *int64, disks *DiskInventory) *MetricCounters {
	sample := &MetricCounters{
		Generation: metricKey(clock.bootID), ClockMicros: clock.micros, MemoryBytes: memory,
		CPU: readHostCPU(metricFile("/proc/stat")), Disk: readHostDisk(metricFile("/proc/diskstats")),
		Network: hostNetwork(), PhysicalDisks: physicalDiskCounters(disks),
	}
	return validCounters(sample)
}

func vmCounters(clock metricClock, vm compute.Definition) *MetricCounters {
	dir := filepath.Join(cgroupRoot, "system.slice", "system-bbhyper\\x2dvm.slice", "bbhyper-vm@"+vm.ID+".service")
	var traffic *ByteCounters
	if vm.NetworkVLAN != 0 {
		traffic = interfaceCounters(network.TapName(vm.ID))
		if traffic != nil {
			// A TAP interface transmits from the host into QEMU and receives from QEMU.
			traffic.Input, traffic.Output = traffic.Output, traffic.Input
		}
	}
	return groupCounters(clock, dir, float64(vm.VCPUs), traffic)
}

func containerCounters(ctx context.Context, clock metricClock, name, path string) *MetricCounters {
	args := []string{"-n", name, "-pH"}
	if path != "" {
		args = append(args, "-P", path)
	}
	command := exec.CommandContext(ctx, "/usr/bin/lxc-info", args...)
	pidOutput, err := command.Output()
	pid, pidErr := strconv.Atoi(strings.TrimSpace(string(pidOutput)))
	if err != nil || pidErr != nil || pid <= 1 {
		return nil
	}
	proc := filepath.Join("/proc", strconv.Itoa(pid))
	dir := containerCgroup(metricFile(filepath.Join(proc, "cgroup")), name)
	if dir == "" {
		return nil
	}
	var traffic *ByteCounters
	hostNet, hostNetErr := os.Stat("/proc/self/ns/net")
	containerNet, containerNetErr := os.Stat(filepath.Join(proc, "ns/net"))
	if hostNetErr == nil && containerNetErr == nil && !os.SameFile(hostNet, containerNet) {
		traffic = parseNetworkDevices(metricFile(filepath.Join(proc, "net/dev")))
	}
	sample := groupCounters(clock, dir, groupCPUCapacity(dir), traffic)
	if sample != nil && dir != containerCgroup(metricFile(filepath.Join(proc, "cgroup")), name) {
		return nil
	}
	return sample
}

func containerCgroup(data, name string) string {
	for _, line := range strings.Split(data, "\n") {
		value, ok := strings.CutPrefix(line, "0::/")
		if !ok {
			continue
		}
		parent := cgroupRoot
		parentName := ""
		for _, component := range strings.Split(value, "/") {
			if component == "" || component == "." || component == ".." {
				break
			}
			parent = filepath.Join(parent, component)
			if component == "lxc.payload."+name || (component == name && (parentName == "lxc" || parentName == "lxc.payload")) {
				return parent
			}
			parentName = component
		}
	}
	return ""
}

func groupCPUCapacity(dir string) float64 {
	cores := float64(runtime.NumCPU())
	cpus := metricFile(filepath.Join(dir, "cpuset.cpus.effective"))
	if cpus != "" {
		var count int
		for _, series := range strings.Split(cpus, ",") {
			first, last, span := strings.Cut(series, "-")
			upTo := first
			if span {
				upTo = last
			}
			start, startErr := strconv.Atoi(first)
			end, endErr := strconv.Atoi(upTo)
			if startErr != nil || endErr != nil || start < 0 || end < start || end > 32767 {
				count = 0
				break
			}
			count += end - start + 1
		}
		if count > 0 {
			cores = float64(count)
		}
	}
	limits := strings.Fields(metricFile(filepath.Join(dir, "cpu.max")))
	if len(limits) == 2 && limits[0] != "max" {
		quota, period := metricNumber(limits[0]), metricNumber(limits[1])
		if quota != nil && period != nil && *quota > 0 && *period > 0 {
			cores = min(cores, float64(*quota)/float64(*period))
		}
	}
	return cores
}

func groupCounters(clock metricClock, dir string, cores float64, traffic *ByteCounters) *MetricCounters {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	sample := &MetricCounters{
		Generation:  metricKey(clock.bootID, strconv.FormatUint(stat.Ino, 10), strconv.FormatFloat(cores, 'g', -1, 64)),
		ClockMicros: clock.micros,
		MemoryBytes: metricNumber(metricFile(filepath.Join(dir, "memory.current"))),
		Disk:        readGroupDisk(metricFile(filepath.Join(dir, "io.stat"))),
		Network:     traffic,
	}
	budget := float64(clock.micros) * cores
	if used := groupCPUUsage(metricFile(filepath.Join(dir, "cpu.stat"))); used != nil && budget >= 1 && budget < math.MaxInt64 {
		sample.CPU = &ProcessorCounters{Busy: *used, Total: int64(budget)}
	}
	latest, err := os.Stat(dir)
	if err != nil || !os.SameFile(info, latest) {
		return nil
	}
	return validCounters(sample)
}

func groupCPUUsage(text string) *int64 {
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "usage_usec" {
			return metricNumber(fields[1])
		}
	}
	return nil
}

func readHostCPU(data string) *ProcessorCounters {
	line, _, _ := strings.Cut(data, "\n")
	fields := strings.Fields(line)
	if len(fields) < 9 || fields[0] != "cpu" {
		return nil
	}
	var result ProcessorCounters
	for index, raw := range fields[1:9] {
		value := metricNumber(raw)
		if value == nil || *value > math.MaxInt64-result.Total {
			return nil
		}
		result.Total += *value
		if index == 4 {
			result.IOWait = value
		}
		// Idle, I/O wait and stolen time do not represent work on this host.
		if index != 3 && index != 4 && index != 7 {
			result.Busy += *value
		}
	}
	return &result
}

func readHostDisk(data string) *ByteCounters {
	var read, write int64
	var sources []string
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 14 {
			continue
		}
		dev := filepath.Join("/sys/class/block", fields[2])
		if _, err := os.Stat(filepath.Join(dev, "device")); err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(dev, "partition")); err == nil {
			continue
		}
		in, out := metricNumber(fields[5]), metricNumber(fields[9])
		if in == nil || out == nil || *in > (math.MaxInt64-read)/512 || *out > (math.MaxInt64-write)/512 {
			return nil
		}
		read += *in * 512
		write += *out * 512
		sources = append(sources, fields[0]+":"+fields[1]+":"+fields[2]+":"+metricFile(filepath.Join(dev, "diskseq")))
	}
	return byteCounters(sources, read, write)
}

func readGroupDisk(data string) *ByteCounters {
	var read, write int64
	var sources []string
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		var in, out *int64
		for _, field := range fields[1:] {
			key, value, _ := strings.Cut(field, "=")
			switch key {
			case "rbytes":
				in = metricNumber(value)
			case "wbytes":
				out = metricNumber(value)
			}
		}
		if in == nil || out == nil || *in > math.MaxInt64-read || *out > math.MaxInt64-write {
			return nil
		}
		read += *in
		write += *out
		sources = append(sources, fields[0])
	}
	return byteCounters(sources, read, write)
}

func hostNetwork() *ByteCounters {
	items, err := os.ReadDir("/sys/class/net")
	if err != nil {
		return nil
	}
	var received, sent int64
	var sources []string
	for _, item := range items {
		if _, err := os.Stat(filepath.Join("/sys/class/net", item.Name(), "device")); err != nil {
			continue
		}
		counter := interfaceCounters(item.Name())
		if counter == nil || counter.Input > math.MaxInt64-received || counter.Output > math.MaxInt64-sent {
			return nil
		}
		received += counter.Input
		sent += counter.Output
		sources = append(sources, counter.Source)
	}
	return byteCounters(sources, received, sent)
}

func interfaceCounters(name string) *ByteCounters {
	dir := filepath.Join("/sys/class/net", name)
	index := metricFile(filepath.Join(dir, "ifindex"))
	received := metricNumber(metricFile(filepath.Join(dir, "statistics/rx_bytes")))
	sent := metricNumber(metricFile(filepath.Join(dir, "statistics/tx_bytes")))
	if index == "" || received == nil || sent == nil || index != metricFile(filepath.Join(dir, "ifindex")) {
		return nil
	}
	return &ByteCounters{Source: metricKey(name, index), Input: *received, Output: *sent}
}

func parseNetworkDevices(data string) *ByteCounters {
	var received, sent int64
	var sources []string
	for _, line := range strings.Split(data, "\n") {
		name, counters, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "" || name == "lo" {
			continue
		}
		fields := strings.Fields(counters)
		if len(fields) != 16 {
			return nil
		}
		in, out := metricNumber(fields[0]), metricNumber(fields[8])
		if in == nil || out == nil || *in > math.MaxInt64-received || *out > math.MaxInt64-sent {
			return nil
		}
		received += *in
		sent += *out
		sources = append(sources, name)
	}
	return byteCounters(sources, received, sent)
}

func byteCounters(sources []string, input, output int64) *ByteCounters {
	if len(sources) == 0 {
		return nil
	}
	sort.Strings(sources)
	return &ByteCounters{Source: metricKey(sources...), Input: input, Output: output}
}

func validCounters(sample *MetricCounters) *MetricCounters {
	if !sample.Valid() {
		return nil
	}
	return sample
}

func metricKey(parts ...string) string {
	key := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(key[:])
}

func metricFile(path string) string {
	data, _ := os.ReadFile(path)
	return strings.TrimSpace(string(data))
}

func metricNumber(value string) *int64 {
	number, err := strconv.ParseInt(value, 10, 64)
	if err != nil || number < 0 {
		return nil
	}
	return &number
}

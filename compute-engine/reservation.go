package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

type Reservation struct {
	CPUs         string `json:"cpus,omitempty"`
	Nodes        string `json:"nodes,omitempty"`
	MemoryMinMiB uint64 `json:"memoryMinMiB,omitempty"`
	MemoryLowMiB uint64 `json:"memoryLowMiB,omitempty"`
	MemoryMaxMiB uint64 `json:"memoryMaxMiB,omitempty"`
}

func numberList(s string) ([]int, error) {
	if s == "" {
		return nil, nil
	}
	var result []int
	for _, item := range strings.Split(s, ",") {
		n, err := strconv.Atoi(item)
		if err != nil || n < 0 || n >= 1024 || strconv.Itoa(n) != item {
			return nil, fmt.Errorf("invalid processor or node %q", item)
		}
		result = append(result, n)
	}
	return result, nil
}

func (r Reservation) validate(d Definition) error {
	if r == (Reservation{}) {
		return nil
	}
	cpus, err := numberList(r.CPUs)
	if err != nil {
		return err
	}
	nodes, err := numberList(r.Nodes)
	if err != nil {
		return err
	}
	if d.Clustered() || d.CPUHotplugCapacity > 0 || d.MemoryHotplug.CapacityMiB > 0 || d.MemoryBalloon.MinimumMiB > 0 {
		return errors.New("reservations require fixed local resources")
	}
	if len(cpus) > 0 && uint(len(cpus)) != d.VCPUs {
		return errors.New("assign exactly one physical CPU per vCPU")
	}
	if len(nodes) > 0 && (len(cpus) == 0 || len(cpus)%len(nodes) != 0 || d.MemoryMiB%uint64(len(nodes)) != 0) {
		return errors.New("NUMA nodes must divide CPU and RAM evenly")
	}
	if r.MemoryMinMiB > r.MemoryLowMiB || r.MemoryLowMiB > d.MemoryMiB || r.MemoryMaxMiB > 1<<40 || r.MemoryMaxMiB != 0 && r.MemoryMaxMiB < d.MemoryMiB+128 {
		return errors.New("require min <= low <= guest RAM and max >= RAM + 128 MiB")
	}
	seen := map[int]bool{}
	for _, cpu := range cpus {
		if seen[cpu] {
			return errors.New("duplicate CPU reservation")
		}
		seen[cpu] = true
	}
	return nil
}

func checkReservations(d Definition, all []Definition, capacity uint64) error {
	used := map[int]string{}
	for _, other := range append(all, d) {

		if other.Reservation.MemoryMinMiB > capacity {
			return errors.New("RAM reservation exceeds host budget")
		}
		capacity -= other.Reservation.MemoryMinMiB
		cpus, err := numberList(other.Reservation.CPUs)
		if err != nil {
			return err
		}
		for _, cpu := range cpus {
			if prev, ok := used[cpu]; ok {
				return fmt.Errorf("CPU %d reserved by %s", cpu, prev)
			}
			used[cpu] = other.ID
		}
	}
	return nil
}

func verifyReservation(d Definition) error {
	if err := d.Reservation.validate(d); err != nil {
		return err
	}
	cpus, _ := numberList(d.Reservation.CPUs)
	nodes, _ := numberList(d.Reservation.Nodes)
	for i, cpu := range cpus {
		path := fmt.Sprintf("/sys/devices/system/cpu/cpu%d", cpu)
		if len(nodes) > 0 {
			path += fmt.Sprintf("/node%d", nodes[i*len(nodes)/len(cpus)])
		}
		if _, err := os.Stat(path); err != nil {
			return err
		}
	}
	all, err := List(DefinitionsDir)
	if err != nil {
		return err
	}
	var others []Definition
	for _, other := range all {
		if other.ID != d.ID {
			others = append(others, other)
		}
	}
	mem, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return err
	}
	var kib uint64
	if _, err = fmt.Sscanf(string(mem), "MemTotal: %d", &kib); err != nil {
		return err
	}
	return checkReservations(d, others, kib/1024*9/10)
}

func SetReservation(ctx context.Context, id string, r Reservation) error {
	return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		d, err := Load(DefinitionsDir, id)
		if err != nil {
			return err
		}
		state, err := PowerState(ctx, id)
		if err != nil {
			return err
		}
		if state != "stopped" {
			return errors.New("stop VM before changing reservations")
		}
		d.Reservation = r
		if err = verifyReservation(d); err != nil {
			return err
		}
		if r == (Reservation{}) {
			if out, e := exec.CommandContext(ctx, "/usr/bin/systemctl", "set-property", "--runtime", "bbhyper-vm@"+id+".service", "MemoryMin=0", "MemoryLow=0", "MemoryMax=infinity").CombinedOutput(); e != nil {
				return fmt.Errorf("reset memory: %w %s", e, out)
			}
		}
		return writeDefinition(DefinitionsDir, d, true)
	})
}

func applyReservation(ctx context.Context, d Definition) error {
	r := d.Reservation
	if r == (Reservation{}) {
		return nil
	}
	if err := verifyReservation(d); err != nil {
		return err
	}
	return applyMemoryPolicy(ctx, "bbhyper-vm@"+d.ID+".service", r)
}
func applyMemoryPolicy(ctx context.Context, unit string, r Reservation) error {
	limit := "infinity"
	if r.MemoryMaxMiB > 0 {
		limit = fmt.Sprintf("%dM", r.MemoryMaxMiB)
	}
	args := []string{"set-property", "--runtime", unit, fmt.Sprintf("MemoryMin=%d", r.MemoryMinMiB<<20), fmt.Sprintf("MemoryLow=%d", r.MemoryLowMiB<<20), "MemoryMax=" + limit}
	if out, err := exec.CommandContext(ctx, "/usr/bin/systemctl", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("memory policy: %w %s", err, out)
	}
	out, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "--property=ControlGroup", "--value", unit).Output()
	group := strings.TrimSpace(string(out))
	if err != nil || !strings.HasPrefix(group, "/") || filepath.Clean(group) != group || filepath.Base(group) != unit {
		return errors.New("unverified memory cgroup")
	}
	if limit != "infinity" {
		limit = strconv.FormatUint(r.MemoryMaxMiB<<20, 10)
	} else {
		limit = "max"
	}
	for name, want := range map[string]string{"memory.max": limit, "memory.min": strconv.FormatUint(r.MemoryMinMiB<<20, 10), "memory.low": strconv.FormatUint(r.MemoryLowMiB<<20, 10)} {
		data, e := os.ReadFile(filepath.Join("/sys/fs/cgroup", group, name))
		if e != nil || strings.TrimSpace(string(data)) != want {
			return fmt.Errorf("unconfirmed %s, expected %s, read %s", name, want, data)
		}
	}
	return nil
}

func numaArguments(args []string, d Definition) ([]string, error) {
	if err := d.Reservation.validate(d); err != nil {
		return nil, err
	}
	nodes, _ := numberList(d.Reservation.Nodes)
	for i, n := range nodes {
		width := int(d.VCPUs) / len(nodes)
		args = append(args, "-object", fmt.Sprintf("memory-backend-ram,id=ram%d,size=%dM,host-nodes=%d,policy=bind,prealloc=on", i, d.MemoryMiB/uint64(len(nodes)), n), "-numa", fmt.Sprintf("node,nodeid=%d,cpus=%d-%d,memdev=ram%d", i, i*width, (i+1)*width-1, i))
	}
	return args, nil
}

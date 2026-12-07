package compute

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

var (
	ErrCPUHotplugUnsupported = errors.New("the running VM has no compatible vCPU hotplug slots")
	ErrCPUHotplugInactive    = errors.New("the VM is not running")
	ErrCPUHotplugConflict    = errors.New("the running CPU layout does not match the saved VM")
	ErrCPUHotplugPending     = errors.New("the running VM has not confirmed the saved number of vCPUs")
)

func (d Definition) MaxVCPUs() uint {
	if d.CPUHotplugCapacity == 0 {
		return d.VCPUs
	}
	return d.CPUHotplugCapacity
}

func (d Definition) ValidCPUTopology() bool {
	return d.VCPUs <= d.MaxVCPUs() && d.CPUTopology.Valid(d.MaxVCPUs())
}

func (d Definition) qemuSMP() string {
	if d.CPUHotplugCapacity == 0 {
		return d.CPUTopology.qemuSMP(d.VCPUs)
	}
	topology := d.CPUTopology
	if topology == (CPUTopology{}) {
		return fmt.Sprintf("cpus=%d,maxcpus=%d,sockets=1,cores=%d,threads=1", d.VCPUs, d.CPUHotplugCapacity, d.CPUHotplugCapacity)
	}
	return fmt.Sprintf("cpus=%d,maxcpus=%d,sockets=%d,cores=%d,threads=%d",
		d.VCPUs, d.CPUHotplugCapacity, topology.Sockets, topology.Cores, topology.Threads)
}

type qmpCPUSlot struct {
	Type       string         `json:"type"`
	Properties map[string]int `json:"props"`
	VCPUs      uint           `json:"vcpus-count"`
	Path       string         `json:"qom-path"`
}

var cpuSlotOrder = [...]string{"socket-id", "die-id", "cluster-id", "module-id", "core-id", "thread-id"}

func CheckLiveCPUHotplug(ctx context.Context, vm Definition) error {
	if !ValidID(vm.ID) || vm.CPUHotplugCapacity == 0 || !vm.ValidCPUTopology() {
		return ErrCPUHotplugUnsupported
	}
	return withMonitor(ctx, SocketPath(vm.ID), func(monitor *qmp) error {
		_, active, err := monitor.cpuHotplugSlots(vm.MaxVCPUs())
		if err != nil {
			return err
		}
		if active != vm.VCPUs {
			return ErrCPUHotplugConflict
		}
		return nil
	})
}

// ApplyLiveCPUHotplug reconciles the running machine to the saved number of
// vCPUs. The caller serializes the operation with VM definition edits.
func ApplyLiveCPUHotplug(ctx context.Context, vm Definition) error {
	if !ValidID(vm.ID) || vm.CPUHotplugCapacity == 0 || !vm.ValidCPUTopology() {
		return ErrCPUHotplugUnsupported
	}
	return applyLiveCPUHotplug(ctx, SocketPath(vm.ID), vm)
}

func applyLiveCPUHotplug(ctx context.Context, socket string, vm Definition) error {
	return withMonitor(ctx, socket, func(monitor *qmp) error {
		slots, active, err := monitor.cpuHotplugSlots(vm.MaxVCPUs())
		if err != nil {
			return err
		}
		if active > vm.VCPUs {
			return ErrCPUHotplugConflict
		}
		for position := active; position < vm.VCPUs; position++ {
			slot := slots[position]
			args := map[string]any{"driver": slot.Type, "id": fmt.Sprintf("bbh-cpu-%d", position)}
			for property, value := range slot.Properties {
				args[property] = value
			}
			if err := monitor.callWith("device_add", args, nil); err != nil {
				return err
			}
		}
		_, count, err := monitor.cpuHotplugSlots(vm.MaxVCPUs())
		if err != nil {
			return err
		}
		if count != vm.VCPUs {
			return ErrCPUHotplugPending
		}
		return nil
	})
}

func (m *qmp) cpuHotplugSlots(maximum uint) ([]qmpCPUSlot, uint, error) {
	var state Status
	if err := m.call("query-status", &state); err != nil {
		return nil, 0, err
	}
	if !state.Running || state.State != "running" {
		return nil, 0, ErrCPUHotplugInactive
	}
	var slots []qmpCPUSlot
	if err := m.call("query-hotpluggable-cpus", &slots); err != nil {
		var rejected qmpRejection
		if errors.As(err, &rejected) && rejected.class == "CommandNotFound" {
			return nil, 0, ErrCPUHotplugUnsupported
		}
		return nil, 0, err
	}
	count, err := sortCPUHotplugSlots(slots, maximum)
	if err != nil {
		return nil, 0, err
	}
	actual, err := m.cpuCount()
	if err != nil {
		return nil, 0, err
	}
	if actual != count {
		return nil, 0, ErrCPUHotplugConflict
	}
	return slots, count, nil
}

func (m *qmp) cpuCount() (uint, error) {
	var cpus []struct {
		Index int `json:"cpu-index"`
	}
	if err := m.call("query-cpus-fast", &cpus); err != nil {
		return 0, err
	}
	return uint(len(cpus)), nil
}

func sortCPUHotplugSlots(slots []qmpCPUSlot, maximum uint) (uint, error) {
	if maximum == 0 || uint(len(slots)) != maximum {
		return 0, ErrCPUHotplugUnsupported
	}
	coordinates := func(slot qmpCPUSlot) [len(cpuSlotOrder)]int {
		var result [len(cpuSlotOrder)]int
		for index, property := range cpuSlotOrder {
			result[index] = slot.Properties[property]
		}
		return result
	}
	slices.SortFunc(slots, func(left, right qmpCPUSlot) int {
		a, b := coordinates(left), coordinates(right)
		return slices.Compare(a[:], b[:])
	})
	var active uint
	for index, slot := range slots {
		if slot.Type == "" || slot.VCPUs != 1 || len(slot.Properties) == 0 ||
			(index > 0 && coordinates(slots[index-1]) == coordinates(slot)) {
			return 0, ErrCPUHotplugUnsupported
		}
		if slot.Path != "" {
			if uint(index) != active {
				return 0, ErrCPUHotplugConflict
			}
			active++
		}
	}
	return active, nil
}

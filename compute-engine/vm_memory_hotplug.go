package compute

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"

	"virtualization-platform/host-os"
)

const MemoryHotplugBlockMiB = 128
const memoryHotplugSlots = 8

type MemoryHotplug struct {
	BaseMiB     uint64                     `json:"baseMiB"`
	CapacityMiB uint64                     `json:"capacityMiB"`
	DIMMsMiB    [memoryHotplugSlots]uint64 `json:"dimmsMiB,omitzero"`
}

func (h MemoryHotplug) FreeSlots() int {
	if h.CapacityMiB == 0 {
		return 0
	}
	for slot, size := range h.DIMMsMiB {
		if size == 0 {
			return memoryHotplugSlots - slot
		}
	}
	return 0
}

var (
	ErrMemoryHotplugUnsupported = errors.New("the running VM has no compatible RAM hotplug capacity")
	ErrMemoryHotplugInactive    = errors.New("the VM is not running")
	ErrMemoryHotplugConflict    = errors.New("the running RAM layout does not match the saved VM")
	ErrMemoryHotplugPending     = errors.New("the running VM has not confirmed the saved RAM")
)

func (h MemoryHotplug) Valid(total uint64) bool {
	if h == (MemoryHotplug{}) {
		return true
	}
	if h.BaseMiB == 0 || h.BaseMiB >= h.CapacityMiB || h.CapacityMiB > math.MaxInt64>>20 ||
		(h.CapacityMiB-h.BaseMiB)%MemoryHotplugBlockMiB != 0 || total < h.BaseMiB || total > h.CapacityMiB {
		return false
	}
	remaining := total - h.BaseMiB
	foundEmpty := false
	for _, size := range h.DIMMsMiB {
		if size == 0 {
			foundEmpty = true
			continue
		}
		if foundEmpty || size%MemoryHotplugBlockMiB != 0 || size > remaining {
			return false
		}
		remaining -= size
	}
	return remaining == 0
}

func (h MemoryHotplug) Expand(current, target uint64) (MemoryHotplug, error) {
	if h.CapacityMiB == 0 || !h.Valid(current) {
		return MemoryHotplug{}, ErrMemoryHotplugUnsupported
	}
	if target <= current || target > h.CapacityMiB || (target-current)%MemoryHotplugBlockMiB != 0 {
		return MemoryHotplug{}, ErrMemoryHotplugConflict
	}
	for slot, size := range h.DIMMsMiB {
		if size == 0 {
			h.DIMMsMiB[slot] = target - current
			return h, nil
		}
	}
	return MemoryHotplug{}, ErrMemoryHotplugUnsupported
}

func (d Definition) qemuMemory() string {
	h := d.MemoryHotplug
	if h.CapacityMiB == 0 {
		return strconv.FormatUint(d.MemoryMiB, 10) + "M"
	}
	return fmt.Sprintf("%dM,slots=%d,maxmem=%dM", h.BaseMiB, memoryHotplugSlots, h.CapacityMiB)
}

func memoryDIMMID(slot int) string    { return fmt.Sprintf("bbh-dimm-%d", slot) }
func memoryBackendID(slot int) string { return fmt.Sprintf("bbh-dimm-memory-%d", slot) }

func (h MemoryHotplug) launchDIMMs(args []string) []string {
	for slot, size := range h.DIMMsMiB {
		if size == 0 {
			break
		}
		backend := memoryBackendID(slot)
		args = append(args, "-object", fmt.Sprintf("memory-backend-ram,id=%s,size=%dM", backend, size),
			"-device", fmt.Sprintf("pc-dimm,id=%s,memdev=%s,slot=%d", memoryDIMMID(slot), backend, slot))
	}
	return args
}

func CheckLiveMemoryHotplug(ctx context.Context, vm Definition) error {
	if !ValidID(vm.ID) || vm.MemoryHotplug.CapacityMiB == 0 || !vm.MemoryHotplug.Valid(vm.MemoryMiB) {
		return ErrMemoryHotplugUnsupported
	}
	return withMonitor(ctx, SocketPath(vm.ID), func(monitor *qmp) error {
		if err := monitor.requireRunningForMemoryHotplug(); err != nil {
			return err
		}
		installed, err := monitor.memoryHotplugLayout(vm.MemoryHotplug)
		if err != nil {
			return err
		}
		if installed != vm.MemoryMiB {
			return ErrMemoryHotplugConflict
		}
		return nil
	})
}

// ApplyLiveMemoryHotplug reconciles the running machine to the saved memory
// layout. The caller serializes the operation with VM definition edits.
func ApplyLiveMemoryHotplug(ctx context.Context, vm Definition) error {
	if err := applyLiveMemoryHotplug(ctx, SocketPath(vm.ID), vm); err != nil {
		return err
	}
	if vm.MemoryBalloon.TargetMiB != 0 {
		return ApplyVMMemoryTarget(ctx, vm)
	}
	return nil
}

func applyLiveMemoryHotplug(ctx context.Context, socket string, vm Definition) error {
	h := vm.MemoryHotplug
	if !ValidID(vm.ID) || h.CapacityMiB == 0 || !h.Valid(vm.MemoryMiB) {
		return ErrMemoryHotplugUnsupported
	}
	return withMonitor(ctx, socket, func(monitor *qmp) error {
		if err := monitor.requireRunningForMemoryHotplug(); err != nil {
			return err
		}
		installed, err := monitor.memoryHotplugLayout(h)
		if err != nil {
			return err
		}
		if installed < vm.MemoryMiB {
			used, total := hostos.ReadMemory()
			if used == nil || total == nil || vm.MemoryMiB-installed > uint64(*total-*used)>>20 {
				return ErrMemoryHotplugPending
			}
		}
		configured := h.BaseMiB
		for slot, size := range h.DIMMsMiB {
			if size == 0 {
				break
			}
			configured += size
			if configured > installed {
				if err := monitor.addMemoryDIMM(slot, size); err != nil {
					return err
				}
			}
		}
		installed, err = monitor.memoryHotplugLayout(h)
		if err != nil {
			return err
		}
		if installed != vm.MemoryMiB {
			return ErrMemoryHotplugPending
		}
		return nil
	})
}

func (m *qmp) requireRunningForMemoryHotplug() error {
	var state Status
	if err := m.call("query-status", &state); err != nil {
		return err
	}
	if !state.Running || state.State != "running" {
		return ErrMemoryHotplugInactive
	}
	return nil
}

func (m *qmp) memoryHotplugLayout(h MemoryHotplug) (uint64, error) {
	var memory struct {
		Size    uint64 `json:"size"`
		MaxSize uint64 `json:"max-size"`
		Slots   uint   `json:"slots"`
	}
	if err := m.callWith("qom-get", map[string]string{"path": "/machine", "property": "memory"}, &memory); err != nil {
		return 0, err
	}
	if memory.Size != h.BaseMiB<<20 || memory.MaxSize != h.CapacityMiB<<20 || memory.Slots != memoryHotplugSlots {
		return 0, ErrMemoryHotplugUnsupported
	}
	var devices []struct {
		Type string `json:"type"`
		Data struct {
			ID      string `json:"id"`
			Backend string `json:"memdev"`
			Slot    *int   `json:"slot"`
			Size    uint64 `json:"size"`
		} `json:"data"`
	}
	if err := m.call("query-memory-devices", &devices); err != nil {
		return 0, err
	}
	if len(devices) > memoryHotplugSlots {
		return 0, ErrMemoryHotplugConflict
	}
	seen := [memoryHotplugSlots]bool{}
	total := h.BaseMiB
	for _, device := range devices {
		dimm := device.Data
		if device.Type != "dimm" || dimm.Slot == nil || *dimm.Slot < 0 || *dimm.Slot >= len(devices) {
			return 0, ErrMemoryHotplugConflict
		}
		slot := *dimm.Slot
		expected := h.DIMMsMiB[slot]
		if seen[slot] || expected == 0 || dimm.Size != expected<<20 ||
			dimm.ID != memoryDIMMID(slot) || dimm.Backend != "/objects/"+memoryBackendID(slot) {
			return 0, ErrMemoryHotplugConflict
		}
		total += expected
		seen[slot] = true
	}
	return total, nil
}

func (m *qmp) addMemoryDIMM(slot int, sizeMiB uint64) error {
	id := memoryBackendID(slot)
	var objects []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := m.callWith("qom-list", map[string]string{"path": "/objects"}, &objects); err != nil {
		return err
	}
	for _, object := range objects {
		if object.Name != id {
			continue
		}
		// An interrupted request can leave its backing object without a DIMM.
		var size uint64
		if object.Type != "child<memory-backend-ram>" {
			return ErrMemoryHotplugConflict
		}
		if err := m.callWith("qom-get", map[string]string{"path": "/objects/" + id, "property": "size"}, &size); err != nil {
			return err
		}
		if size != sizeMiB<<20 {
			return ErrMemoryHotplugConflict
		}
		return m.attachMemoryDIMM(slot, id)
	}
	if err := m.callWith("object-add", map[string]any{"qom-type": "memory-backend-ram", "id": id, "size": sizeMiB << 20}, nil); err != nil {
		return err
	}
	return m.attachMemoryDIMM(slot, id)
}

func (m *qmp) attachMemoryDIMM(slot int, backend string) error {
	return m.callWith("device_add", map[string]any{
		"driver": "pc-dimm", "id": memoryDIMMID(slot), "memdev": backend, "slot": slot,
	}, nil)
}

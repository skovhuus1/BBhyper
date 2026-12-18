package compute

// Both restore paths materialize the saved virtual hardware. Keep placement,
// network attachment, disk identity and automatic startup out of this copy.
func restoredHardware(src Definition, id, name string, modernAvailable func() bool) (Definition, error) {
	if src.ModernCPU && !modernAvailable() {
		return Definition{}, ErrModernCPUUnavailable
	}
	vm := Definition{
		Version: Version, ID: id, Name: name,
		VCPUs: src.VCPUs, CPUTopology: src.CPUTopology, CPUPolicy: src.CPUPolicy,
		ModernCPU: src.ModernCPU, NestedVirtualization: src.NestedVirtualization,
		CPUHotplugCapacity: src.CPUHotplugCapacity, MemoryMiB: src.MemoryMiB,
		MemoryBalloon: src.MemoryBalloon, MemoryHotplug: src.MemoryHotplug,
		DiskGiB: 1, DiskBus: src.DiskBus, DiskLimits: src.DiskLimits,
		DataDiskController: src.DataDiskController,
		StartPolicy:        VMStartPolicy{DelaySeconds: src.StartPolicy.DelaySeconds},
		GuestFirmware:      src.GuestFirmware, GuestAgentEnabled: src.GuestAgentEnabled,
		BootOrder: src.BootOrder, Protection: src.Protection,
		NetworkHotplug: src.NetworkHotplug, NICModel: src.NICModel, NetworkEgressKBps: src.NetworkEgressKBps,
	}
	vm.SetGuestPolicy(src.GuestPolicy)
	return vm, nil
}

func supportsSnapshotRestore(vm Definition) bool {
	return !vm.ZFSVolume.Valid() && vm.DataDisks == (VMDataDisks{})
}

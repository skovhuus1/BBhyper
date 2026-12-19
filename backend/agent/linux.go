package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"virtualization-platform/backend/media"
	"virtualization-platform/backend/nodejoin"
	"virtualization-platform/compute-engine"
	"virtualization-platform/container-engine"
	"virtualization-platform/host-os"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
	"virtualization-platform/update-engine"
)

type Linux struct {
	AgentID        string
	Version        string
	UpdateInstall  *update.NodeInstallReceipt
	BootUpdates    bool
	BootReboot     bool
	HostRestart    bool
	HostConsole    bool
	ISOPeer        bool
	Disks          *DiskMonitor
	GuestIPs       *network.GuestAddressMonitor
	ZFSPerformance *ZFSPerformanceMonitor
}

type observations struct {
	runtime    Runtime
	resources  []Resource
	incomplete bool
}

func (l Linux) Inventory(ctx context.Context) (Snapshot, error) {
	if runtime.GOOS != "linux" {
		return Snapshot{}, errors.New("the BBhyper agent requires Linux")
	}
	hostname, err := os.Hostname()
	if err != nil {
		return Snapshot{}, err
	}
	kernel, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return Snapshot{}, err
	}
	role := hostos.InstallationRole()
	guestRuntime := hostos.GuestRuntimeAllowed(role)
	virtualMachines := make(chan observations, 1)
	storagePools := make(chan observations, 1)
	containers := make(chan observations, 1)
	zfsPools := make(chan storage.ZFSInventory, 1)
	multipathLUNs := make(chan storage.MultipathInventory, 1)
	clock := readMetricClock()
	hardware := make(chan *HostHardware, 1)
	go func() { hardware <- readHostHardware(ctx, clock) }()
	if guestRuntime {
		go func() { virtualMachines <- readQEMU(ctx, hostname, clock, l.GuestIPs) }()
		go func() { containers <- readLXC(ctx, hostname, clock) }()
	} else {
		virtualMachines <- observations{}
		containers <- observations{}
	}
	go func() { storagePools <- readStorage(l.AgentID, hostname, clock, guestRuntime) }()
	go func() { multipathLUNs <- storage.ObserveMultipath(ctx) }()
	go func() {
		pools := storage.ObserveZFS(ctx)
		if compute.ZFSSystemDiskReady() {
			pools = storage.WithVMVolumeCapacity(ctx, pools)
		}
		zfsPools <- pools
	}()

	cores := float64(runtime.NumCPU())
	device, err := os.Stat("/dev/kvm")
	host := Resource{Kind: "host", ExternalID: l.AgentID, Name: hostname, Node: hostname, Status: "online", CPUCapacity: &cores}
	host.MemoryBytes, host.TotalMemory = hostMemory()
	if pressure, err := os.ReadFile("/proc/pressure/memory"); err == nil {
		host.MemoryPressure = memoryStallAverage(string(pressure))
	}
	disks := l.Disks.inventory()
	host.Metrics = hostCounters(clock, host.MemoryBytes, disks)
	qemu, localStorage, lxc := <-virtualMachines, <-storagePools, <-containers
	zfs := <-zfsPools
	multipath := <-multipathLUNs
	if host.Metrics != nil {
		host.Metrics.ZFSPerformance = l.ZFSPerformance.inventory(zfs)
	}
	result := Snapshot{
		Protocol: ProtocolVersion, AgentID: l.AgentID, SystemUUID: nodejoin.SystemUUID(), Hostname: hostname, Version: l.Version, Kernel: strings.TrimSpace(string(kernel)),
		Capabilities: Capabilities{InstallationRole: role, KVMDevice: guestRuntime && err == nil && device.Mode()&os.ModeCharDevice != 0, QEMU: qemu.runtime, Storage: localStorage.runtime, LXC: lxc.runtime, ZFS: &zfs},
		Resources:    []Resource{host}, UpdateInstall: l.UpdateInstall, Disks: disks,
		StorageInventoryIncomplete: localStorage.incomplete,
	}
	result.Capabilities.HostHardware = <-hardware
	result.Capabilities.Multipath = &multipath
	result.Capabilities.StorageLinks = storage.ObserveStorageLinks()
	result.Capabilities.HostConsole = l.HostConsole
	if l.HostRestart {
		bootID := update.HostRestartBootID()
		if ValidID(bootID) {
			if restart, err := update.HostRestartStatus(bootID); err == nil {
				result.Capabilities.HostRestartBootID = bootID
				result.HostRestart = restart
			}
		}
	}
	if l.BootUpdates {
		result.Capabilities.BootUpdates = true
		result.Capabilities.BootReboot = l.BootReboot
		if scheduled, err := update.BootNodeUpdateStatus(); err == nil {
			observation := update.ObserveBootNode(scheduled)
			result.UpdateBoot = &observation
		}
	}
	if guestRuntime {
		result.Capabilities.LocalDatastoreManagement = storage.LocalDatastoreReady()
		result.Capabilities.RecoveryDiskInventory = true
		result.Capabilities.RecoveryDiskAnalysis = true
		result.Capabilities.RecoveryDiskFileBrowse = compute.RecoveryDiskFileBrowserReady()
		result.Capabilities.RecoveryDiskFileDownload = result.Capabilities.RecoveryDiskFileBrowse
		result.Capabilities.BackupFileRecovery = result.Capabilities.RecoveryDiskFileDownload
		result.Capabilities.BackupFileRecoveryOffsite = result.Capabilities.BackupFileRecovery && compute.BackupFilePreparationReady()
		result.Capabilities.BackupMount = result.Capabilities.BackupFileRecovery && compute.BackupMountSessionReady()
		result.Capabilities.VMBackupCopy = compute.VMBackupCopyReady()
		result.Capabilities.VMBackupOffsiteVerify = compute.VMBackupOffsiteVerificationReady()
		result.Capabilities.VMBackupRetention = compute.VMBackupRetentionReady()
		result.Capabilities.ISOShared = compute.ConfiguredISOSharing()
		result.Capabilities.ISOPeer = l.ISOPeer
	}
	result.Capabilities.VMCreate = qemu.runtime.Available
	if result.Capabilities.VMCreate {
		result.Capabilities.VMHostStorage = vmHostStorage("/var/lib")
		result.Capabilities.VMCreateSATA = true
		result.Capabilities.VMModernCPU = compute.VMModernCPUAvailable()
		result.Capabilities.GuestFirmware = compute.AvailableGuestFirmware()
		result.Capabilities.VMGuestAgent = true
		result.Capabilities.VMObservedIPs = l.GuestIPs != nil
		result.Capabilities.VMMemoryBalloon = true
		result.Capabilities.VMMemoryHotplug = result.Capabilities.KVMDevice
		result.Capabilities.VMDataDisks = result.Capabilities.KVMDevice
		result.Capabilities.VMDataDiskConnection = result.Capabilities.VMDataDisks
		result.Capabilities.VMDataDiskTransfer = result.Capabilities.VMDataDiskConnection
		if result.Capabilities.VMDataDisks {
			result.Capabilities.VMDataStores, _ = compute.VMDataStores(ctx)
			result.Capabilities.VMMountedSystemDisk = len(result.Capabilities.VMDataStores) != 0
		}
		result.Capabilities.VMCPUHotplug = result.Capabilities.KVMDevice
		result.Capabilities.VMBootOrder = true
		result.Capabilities.VMProtection = true
		result.Capabilities.VMCPUTopology = true
		result.Capabilities.VMCPUPolicy = compute.CPUControllerAvailable()
		result.Capabilities.VMStartPolicy = compute.VMAutostartEnabled(ctx)
		result.Capabilities.VMStartDependencies = result.Capabilities.VMStartPolicy
		result.Capabilities.VMNICModels = compute.AvailableVMNICModels(ctx)
		result.Capabilities.VMNestedVirtualization = compute.VMSupportedNestedVirtualization()
		result.Capabilities.VMDiskImport = compute.VMImportReady()
		result.Capabilities.VMCloudInit = result.Capabilities.VMDiskImport && compute.UbuntuToolReady()
		result.Capabilities.VMDocker = result.Capabilities.VMCloudInit && result.Capabilities.VMGuestAgent
		result.Capabilities.VMMountedDiskImport = result.Capabilities.VMMountedSystemDisk && compute.VMMountedDiskImportReady()
		result.Capabilities.VMImportModernCPU = result.Capabilities.VMDiskImport && result.Capabilities.VMModernCPU
		result.Capabilities.RecoveryDiskImport = result.Capabilities.RecoveryDiskInventory && result.Capabilities.VMDiskImport
		result.Capabilities.VMPackageImport = result.Capabilities.VMDiskImport
		result.Capabilities.VMXVAImport = result.Capabilities.VMPackageImport
		result.Capabilities.VMExport = compute.VMExportReady()
		result.Capabilities.VMFileStorageMove = result.Capabilities.VMMountedSystemDisk && compute.VMFileStorageMoveReady()
		result.Capabilities.VMStorageMove = zfs.Datasets && compute.ZFSSystemDiskReady() && compute.VMStorageMoveReady()
		result.Capabilities.VMLocalReplication = zfs.Datasets && compute.ZFSSystemDiskReady() && compute.LocalReplicationReady()
		result.Capabilities.VMQCOW2Replication = result.Capabilities.VMDataDisks && compute.LocalQCOW2ReplicationReady()
		result.Capabilities.VMLiveQCOW2Replication = result.Capabilities.VMQCOW2Replication
		result.Capabilities.VMQCOW2ReplicaPeer = result.Capabilities.VMQCOW2Replication &&
			len(result.Capabilities.VMDataStores) != 0 && replicaPeerReady()
		result.Capabilities.VMStorageLiveMove = result.Capabilities.VMStorageMove
		result.Capabilities.VMMixedStorageMove = result.Capabilities.VMStorageMove && compute.VMFileStorageMoveReady()
		result.Capabilities.VMBackup = compute.VMBackupReady()
		result.Capabilities.VMBackupTracking = result.Capabilities.VMBackup && compute.VMBackupTrackingReady()
		result.Capabilities.VMLiveBackup = result.Capabilities.VMBackupTracking
		result.Capabilities.VMFilesystemSnapshots = compute.VMFilesystemSnapshotsReady()
		result.Capabilities.VMSnapshotRestore = compute.VMFilesystemSnapshotRestoreReady()
		result.Capabilities.VMSnapshotReplace = result.Capabilities.VMSnapshotRestore
		result.Capabilities.VMRestore = compute.VMRestoreReady()
		if result.Capabilities.VMRestore {
			result.Capabilities.VMRestoreDataStores, _ = compute.VMRestoreDataStores(ctx)
		}
		result.Capabilities.VMRestoreReplacement = result.Capabilities.VMRestore
		result.Capabilities.VMRestoreMountedReplace = compute.VMRestoreMountedReplaceReady()
		result.Capabilities.VMRestoreNetworkMapping = result.Capabilities.VMRestore
		result.Capabilities.VMRestoreOffsite = result.Capabilities.VMRestore && compute.VMRestoreOffsiteReady()
		result.Capabilities.VMRestoreZFS = zfs.Datasets && result.Capabilities.VMRestore && compute.ZFSSystemDiskReady()
		result.Capabilities.VMRestoreReplacementZFS = result.Capabilities.VMRestoreZFS && result.Capabilities.VMRestoreReplacement
		result.Capabilities.BackupDiskRestore = result.Capabilities.VMDiskImport && compute.BackupDiskRestoreReady()
		result.Capabilities.BackupDiskRestoreStorage = result.Capabilities.BackupDiskRestore && compute.BackupDiskRestoreStorageReady()
		result.Capabilities.BackupDiskRestoreOffsite = result.Capabilities.BackupDiskRestore && compute.BackupDiskRestoreOffsiteReady()
		result.Capabilities.VMBackupCheck = compute.VMBackupCheckReady()
		result.Capabilities.VMReplicaRestoreCheck = compute.VMReplicaRestoreCheckReady()
		result.Capabilities.VMReplicaNetworkExercise = compute.VMReplicaNetworkExerciseReady()
		result.Capabilities.VMReplicaExerciseStream = compute.VMReplicaExerciseParticipantReady()
		result.Capabilities.VMBackupCheckSchedule = result.Capabilities.VMBackupCheck
		result.Capabilities.VMBackupRemoteCheck = compute.VMBackupRemoteCheckReady()
		result.Capabilities.VMExportImport = result.Capabilities.VMPackageImport && result.Capabilities.VMExport
		result.Capabilities.VMImportTransfer = result.Capabilities.VMPackageImport && compute.VMImportTransferReady()
	}
	result.Capabilities.ISOLibrary = result.Capabilities.VMCreate || result.Capabilities.ISOShared || result.Capabilities.ISOPeer
	result.Capabilities.VMPower = result.Capabilities.VMCreate
	result.Capabilities.VMEdit = result.Capabilities.VMCreate
	result.Capabilities.VMDiskResize = result.Capabilities.VMCreate
	if result.Capabilities.VMDataDisks && compute.VMDataDiskToolsReady() {
		result.Capabilities.VMDataDiskResize = true
		result.Capabilities.VMDataDiskRemoval = result.Capabilities.VMDataDiskConnection
	}
	result.Capabilities.VMDiskLimits = result.Capabilities.VMCreate
	result.Capabilities.VMDelete = result.Capabilities.VMCreate
	result.Capabilities.ContainerManagement = lxc.runtime.Available && container.JobReady()
	if result.Capabilities.ContainerManagement {
		result.Capabilities.ContainerTemplates = container.Templates()
	}
	result.Capabilities.VMFinishInstallation = result.Capabilities.VMCreate
	result.Capabilities.UbuntuAutoinstall = result.Capabilities.VMCreate && result.Capabilities.KVMDevice &&
		compute.UbuntuToolReady() && directoryWritable(compute.UbuntuCredentialsDir)
	result.Capabilities.UbuntuStaticNetwork = result.Capabilities.UbuntuAutoinstall
	result.Capabilities.ISOImport = guestRuntime && localStorage.resources[0].Status == "available" && directoryWritable(compute.MediaDir)
	result.Capabilities.ISOUpload = result.Capabilities.ISOImport
	result.Capabilities.ISOURL = result.Capabilities.ISOImport
	result.Capabilities.ISOSHA512 = result.Capabilities.ISOImport
	if result.Capabilities.ISOImport {
		if storage.LocalDatastoreReady() {
			result.Capabilities.LocalISOStores, _ = storage.LocalISOStores()
		}
		_, verifierErr := exec.LookPath("gpgv")
		result.Capabilities.ISOPublisherSignature = verifierErr == nil
		if result.Capabilities.ISOPublisherSignature {
			result.Capabilities.ISOPublisherSigners = media.ISOPublisherSigners()
		}
	}
	result.Capabilities.ISODelete = result.Capabilities.ISOImport && result.Capabilities.ISOLibrary
	result.Capabilities.CatalogVM = result.Capabilities.VMCreate && result.Capabilities.ISOImport
	if qemu.runtime.Available {
		result.Capabilities.ISOMedia = listISOMedia()
		internetInstalled := network.InternetSharingInstalled()
		if internetInstalled {
			result.Capabilities.GuestInternetIssue = "not_ready"
		} else {
			result.Capabilities.GuestInternetIssue = "missing_dependency"
		}
		if network.Available(ctx) {
			result.Capabilities.PortGroups, _ = network.Groups(network.GroupsDir)
			if !internetInstalled || !network.InternetSharingReady() {
				result.Capabilities.PortGroups = slices.DeleteFunc(result.Capabilities.PortGroups, func(group network.PortGroup) bool {
					return group.InternetSharing
				})
			} else if slices.ContainsFunc(result.Capabilities.PortGroups, func(group network.PortGroup) bool { return group.InternetSharing }) {
				result.Capabilities.GuestInternetIssue = ""
			}
			result.Capabilities.PortGroupManagement = len(result.Capabilities.PortGroups) > 0 && directoryWritable(network.GroupsDir)
			result.Capabilities.PortGroupLifecycle = result.Capabilities.PortGroupManagement
			result.Capabilities.PortMirroring = result.Capabilities.PortGroupManagement
			result.Capabilities.SharedPortGroups = result.Capabilities.PortGroupLifecycle
			_, ifquery := os.Stat("/usr/sbin/ifquery")
			result.Capabilities.GuestUplinkManagement = result.Capabilities.PortGroupLifecycle && ifquery == nil
			result.Capabilities.GuestLANUplink = result.Capabilities.GuestUplinkManagement
			if result.Capabilities.GuestLANUplink {
				lan, linkUp, untagged := network.DefaultLANUplink(ctx)
				for _, group := range result.Capabilities.PortGroups {
					if group.VLAN == lan.VLAN && group.Generation == lan.Generation && !group.InternetSharing {
						result.Capabilities.DefaultLANVLAN = lan.VLAN
						result.Capabilities.DefaultLANLinkUp = linkUp
						result.Capabilities.DefaultLANUntagged = untagged
						break
					}
				}
			}
			result.Capabilities.VMNetworkRate = result.Capabilities.VMEdit && result.Capabilities.PortGroupManagement
			result.Capabilities.VMMultipleNetworkAdapters = result.Capabilities.VMEdit && len(result.Capabilities.PortGroups) > 0
			result.Capabilities.VMNetworkHotplug = result.Capabilities.VMEdit && result.Capabilities.KVMDevice
			result.Capabilities.VMGuestPolicy = result.Capabilities.VMNetworkRate && network.GuestPolicyAvailable(ctx)
			result.Capabilities.VMNetworkPriority = result.Capabilities.VMGuestPolicy
			_, module := os.Stat("/sys/module/vxlan")
			result.Capabilities.VXLANManagement = result.Capabilities.PortGroupLifecycle && module == nil
			result.Capabilities.VXLANMonitoring = result.Capabilities.VXLANManagement
		}
	}
	result.Resources = append(result.Resources, qemu.resources...)
	result.Resources = append(result.Resources, lxc.resources...)
	result.Resources = append(result.Resources, localStorage.resources...)
	return result, ctx.Err()
}

func hostMemory() (used, total *int64) { return hostos.ReadMemory() }

// memoryStallAverage reads the Linux PSI share of time when at least one task
// was waiting for memory over the last minute.
func memoryStallAverage(data string) *float64 {
	for line := range strings.SplitSeq(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "some" {
			continue
		}
		for _, field := range fields[1:] {
			value, ok := strings.CutPrefix(field, "avg60=")
			if !ok {
				continue
			}
			percent, err := strconv.ParseFloat(value, 64)
			if err == nil && percent >= 0 && percent <= 100 {
				return &percent
			}
			return nil
		}
	}
	return nil
}

func readQEMU(ctx context.Context, hostname string, clock metricClock, guestIPs *network.GuestAddressMonitor) observations {
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	version, err := exec.CommandContext(ctx, compute.QEMU, "--version").Output()
	if err != nil {
		return observations{}
	}
	firstLine, _, _ := strings.Cut(string(version), "\n")
	fields := strings.Fields(firstLine)
	if len(fields) < 4 || fields[0] != "QEMU" {
		return observations{}
	}
	machines, err := compute.List(compute.DefinitionsDir)
	if err != nil {
		return observations{}
	}
	result := observations{runtime: Runtime{Available: true, Version: fields[3]}}
	var failed map[string]bool
	if len(machines) > 0 {
		failed = failedVMServices(ctx)
	}
	expectedVolumes := make(map[string]storage.VMVolumeRef)
	for _, machine := range machines {
		if machine.ZFSVolume.Valid() {
			expectedVolumes[machine.ID] = machine.ZFSVolume
		}
	}
	nativeStorage := storage.ObserveVMVolumeStorage(ctx, expectedVolumes)
	for _, machine := range machines {
		state, _ := compute.ObserveVMRuntime(ctx, machine)
		if ctx.Err() != nil {
			return observations{}
		}
		cores := float64(machine.VCPUs)
		status := domainState(state.State)
		switch {
		case (status == "stopped" || status == "unknown") && state.StorageFault == "" && failed[machine.ID]:
			status = "crashed"
		case status == "stopped" && failed == nil:
			status = "unknown"
		}
		var metrics *MetricCounters
		if status == "running" || status == "suspended" {
			metrics = vmCounters(clock, machine)
		}
		var systemDisk compute.VMDiskObservation
		var layout compute.ManagedVMState
		var layoutErr error
		var systemDiskUnavailable bool
		if !machine.ZFSVolume.Valid() || machine.DataDisks != (compute.VMDataDisks{}) {
			layout, layoutErr = compute.InspectVMState("/var/lib", machine.ID)
		}
		if machine.ZFSVolume.Valid() {
			if observed, ok := nativeStorage[machine.ID]; ok {
				if observed.AllocatedBytes != nil {
					systemDisk.AllocatedBytes = sizeBytes(*observed.AllocatedBytes, 1)
				}
				systemDisk.SnapshotDependencies = &observed.SnapshotDependencies
			}
		} else if machine.SystemDiskStorageID != "" {
			disk, err := compute.InspectVMDisks(ctx, "/var/lib", machine)
			systemDiskUnavailable = err != nil
			systemDisk = disk.SystemDisk
		} else if layoutErr == nil {
			systemDisk = layout.SystemDisk
			if !layout.Disk {
				systemDisk.AllocatedBytes = new(int64)
			}
		}
		var ubuntuPhase string
		if machine.UbuntuAutoinstall {
			phase, err := compute.UbuntuInstallation(machine.ID)
			switch {
			case machine.FinishedInstallation.Name != "":
				ubuntuPhase = compute.UbuntuVerified
			case err == nil:
				ubuntuPhase = phase
			default:
				ubuntuPhase = "unknown"
			}
		}
		var mtu int
		var observedIPs []string
		var linkUp, policyActive *bool
		if machine.NetworkVLAN != 0 && (status == "running" || status == "suspended") {
			if tap, err := net.InterfaceByName(network.TapName(machine.ID)); err == nil {
				mtu = tap.MTU
				if machine.GuestPolicy != (network.GuestPolicy{}) {
					policyActive = new(network.GuestPolicyObserved(ctx, machine.ID, machine.GuestPolicy))
				}
				linkUp = new(tap.Flags&(net.FlagUp|net.FlagRunning) == net.FlagUp|net.FlagRunning)
				if *linkUp && status == "running" {
					observedIPs = guestIPs.Addresses(machine.ID, tap.Index, machine.NetworkVLAN)
				}
			}
		}
		var additional []VMNetworkAdapterResource
		for _, adapter := range machine.AdditionalNetworkAdapters.Items() {
			portID := network.VMPortID(machine.ID, adapter.Slot)
			resource := VMNetworkAdapterResource{VMNetworkAdapter: adapter, MACAddress: network.MAC(portID)}
			if adapter.Connected() && (status == "running" || status == "suspended") {
				if tap, err := net.InterfaceByName(network.TapName(portID)); err == nil {
					resource.MTU = tap.MTU
					resource.LinkUp = new(tap.Flags&(net.FlagUp|net.FlagRunning) == net.FlagUp|net.FlagRunning)
					if *resource.LinkUp && status == "running" {
						resource.ObservedIPs = guestIPs.Addresses(portID, tap.Index, adapter.VLAN)
					}
					if adapter.Policy != (network.GuestPolicy{}) {
						resource.PolicyActive = new(network.GuestPolicyObserved(ctx, portID, adapter.Policy))
					}
				}
			}
			additional = append(additional, resource)
		}
		var dataDisks []VMDataDiskResource
		for slot, disk := range machine.DataDisks {
			if disk != (compute.VMDataDisk{}) {
				observed := compute.ObserveVMDataDiskStorage(ctx, machine.ID, layout, disk)
				dataDisks = append(dataDisks, VMDataDiskResource{
					VMDataDisk: disk, Attached: state.AttachedDataDisks[slot],
					Backing: observed.Backing, AllocatedBytes: observed.AllocatedBytes,
					SnapshotDependencies: observed.SnapshotDependencies,
				})
			}
		}
		diskBus := machine.DiskBus
		if diskBus == "" {
			diskBus = compute.DiskBusVirtIO
		}
		liveEligible := machine.LiveQCOW2ReplicaConfigured() &&
			(systemDisk.SnapshotDependencies == nil || systemDisk.SnapshotDependencies.Snapshots == 0) &&
			!slices.ContainsFunc(dataDisks, func(disk VMDataDiskResource) bool {
				return status == "running" && !disk.Attached || disk.SnapshotDependencies != nil && disk.SnapshotDependencies.Snapshots != 0
			})
		result.resources = append(result.resources, Resource{
			Kind: "vm", ExternalID: machine.ID, Name: machine.Name, Node: hostname, Status: status,
			CPUCapacity: &cores, TotalMemory: sizeBytes(machine.MemoryMiB, 1<<20), TotalDisk: sizeBytes(machine.SystemDiskBytes(), 1),
			MemoryBalloon: machine.MemoryBalloon, MemoryActualBytes: state.MemoryActualBytes,
			MemoryHotplug: machine.MemoryHotplug, InstalledMemoryMiB: state.InstalledMemoryMiB,
			DiskAllocatedBytes: systemDisk.AllocatedBytes, SystemDiskDiscard: state.SystemDiskDiscard, SystemDiskBus: diskBus,
			DataDisks: dataDisks, DataDiskController: machine.DataDiskController, Clustered: machine.Clustered(),
			SystemDiskZFSPoolGUID: machine.ZFSVolume.PoolGUID,
			SystemDiskStorageID:   machine.SystemDiskStorageID,
			SystemDiskUnavailable: systemDiskUnavailable,
			SystemDiskBacking:     systemDisk.Backing,
			SystemDiskSnapshots:   systemDisk.SnapshotDependencies,
			QCOW2LiveEligible:     liveEligible,
			StorageFault:          state.StorageFault,
			StoragePolicy:         machine.StoragePolicy,
			ISO:                   machine.ISO, ISOStorageID: machine.ISOStorageID, ExternalISO: machine.ExternalISO, ISOSHA256: machine.ISOSHA256, ISOTemporary: machine.ISOTemporary,
			InstallationFinished:      machine.FinishedInstallation != (compute.ISOAttachment{}),
			ISOCanPin:                 machine.ISOCacheID != "",
			UbuntuInstallPhase:        ubuntuPhase,
			NetworkVLAN:               machine.NetworkVLAN,
			AdditionalNetworkAdapters: additional,
			NetworkHotplug:            machine.NetworkHotplug,
			NICModel:                  machine.NICModel,
			NetworkGeneration:         machine.NetworkGeneration,
			NetworkEgressKBps:         machine.NetworkEgressKBps,
			GuestPolicy:               machine.GuestPolicy,
			GuestPolicyActive:         policyActive,
			NetworkMTU:                mtu,
			NetworkLinkUp:             linkUp,
			NetworkObservedIPs:        observedIPs,
			Paused:                    state.State == "paused",
			ConfigurationRevision:     machine.Revision(),
			GuestFirmware:             machine.GuestFirmware,
			GuestAgentEnabled:         machine.GuestAgentEnabled,
			DockerHost:                machine.CloudInit.Docker,
			NestedVirtualization:      machine.NestedVirtualization,
			PCIReservation:            compute.ObservePCI(machine.ID),
			ModernCPU:                 new(machine.ModernCPU),
			BootOrder:                 machine.BootOrder,
			Protection:                machine.Protection,
			CPUTopology:               machine.CPUTopology,
			CPUHotplugCapacity:        machine.CPUHotplugCapacity,
			ActualVCPUs:               state.ActualVCPUs,
			CPUPolicy:                 machine.CPUPolicy,
			StartPolicy:               machine.StartPolicy,
			DiskLimits:                machine.DiskLimits,
			Metrics:                   metrics,
		})
	}
	return result
}

func readStorage(agentID, hostname string, clock metricClock, guestRuntime bool) observations {
	result := storageDirectory(agentID, hostname, compute.MediaDir)
	if guestRuntime {
		datastores, err := storage.ObserveLocalDatastoreUsage()
		if err != nil {
			result.incomplete = true
		}
		for _, datastore := range datastores {
			resource := Resource{Kind: "storage", ExternalID: datastore.ID, Node: hostname, Name: datastore.Name,
				Status: "unavailable", StorageFilesystem: datastore.Filesystem}
			if datastore.Total != nil {
				resource.Status = "available"
				resource.DiskBytes, resource.TotalDisk, resource.StorageFreeBytes = datastore.Used, datastore.Total, datastore.Free
				resource.StorageBacking = datastore.Backing
				resource.StorageVMStoreID = datastore.VMStoreID
				resource.Metrics = datastoreCounters(clock, datastore.DeviceNumber, datastore.MountID)
			}
			result.resources = append(result.resources, resource)
		}
	}
	return result
}

func storageDirectory(agentID, hostname, directory string) observations {
	id := sha256.Sum256([]byte("bbhyper-storage:" + agentID + ":" + directory))
	id[6] = id[6]&0x0f | 0x80
	id[8] = id[8]&0x3f | 0x80
	resource := Resource{
		Kind: "storage", ExternalID: fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:16]),
		Name: "ISO storage", Node: hostname, Status: "unavailable",
	}
	if info, err := os.Stat(directory); err == nil && info.IsDir() {
		resource.DiskBytes, resource.TotalDisk = diskUsage(directory)
		resource.StorageBacking = storage.FileBlockBacking(info)
	}
	if resource.TotalDisk != nil {
		resource.Status = "available"
	}
	return observations{runtime: Runtime{Available: true}, resources: []Resource{resource}}
}

func failedVMServices(ctx context.Context) map[string]bool {
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, "/usr/bin/systemctl", "--no-pager", "--no-legend", "--plain",
		"--type=service", "--state=failed", "list-units", "bbhyper-vm@*.service")
	cmd.Env = []string{"LANG=C", "LC_ALL=C", "PATH=/usr/bin:/bin"}
	output := limitedOutput{remaining: 1 << 20}
	cmd.Stdout = &output
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return nil
	}
	return parseFailedVMServices(output.buffer.String())
}

func parseFailedVMServices(output string) map[string]bool {
	ids := make(map[string]bool)
	for line := range strings.SplitSeq(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[2] != "failed" {
			continue
		}
		unit, prefix := strings.CutPrefix(fields[0], "bbhyper-vm@")
		id, suffix := strings.CutSuffix(unit, ".service")
		if prefix && suffix && ValidID(id) {
			ids[id] = true
		}
	}
	return ids
}

func sizeBytes(value, multiplier uint64) *int64 {
	if value > math.MaxInt64/multiplier {
		return nil
	}
	result := int64(value * multiplier)
	return &result
}

func domainState(state string) string {
	switch state {
	case "running":
		return "running"
	case "paused", "suspended", "prelaunch":
		return "suspended"
	case "shutdown":
		return "stopping"
	case "stopped":
		return "stopped"
	case "internal-error", "guest-panicked":
		return "crashed"
	default:
		return "unknown"
	}
}

func readLXC(ctx context.Context, hostname string, clock metricClock) observations {
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	data, err := lxcOutput(ctx, "--fancy", "--fancy-format=name,state")
	if err != nil {
		return observations{}
	}
	containers, err := lxcInventory(string(data), hostname)
	if err != nil {
		return observations{}
	}
	managed, err := container.List(ctx)
	if err != nil {
		return observations{}
	}
	version, _ := lxcOutput(ctx, "--version")
	for i := range containers {
		if ctx.Err() != nil {
			break
		}
		if containers[i].Status == "running" || containers[i].Status == "suspended" {
			containers[i].Metrics = containerCounters(ctx, clock, containers[i].ExternalID, "")
		}
	}
	for _, guest := range managed {
		item := Resource{
			Kind: "container", ExternalID: container.InventoryPrefix + guest.ID, Name: guest.Name,
			Node: hostname, Status: guest.State, ContainerManaged: true, ContainerPrivileged: guest.Privileged,
		}
		if ctx.Err() == nil && (item.Status == "running" || item.Status == "suspended") {
			item.Metrics = containerCounters(ctx, clock, guest.ID, container.Root)
		}
		containers = append(containers, item)
	}
	return observations{runtime: Runtime{Available: true, Version: strings.TrimSpace(string(version))}, resources: containers}
}

func lxcOutput(ctx context.Context, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, "/usr/bin/lxc-ls", args...)
	command.Env = []string{"LANG=C", "LC_ALL=C", "PATH=/usr/bin:/usr/sbin:/bin:/sbin"}
	output := limitedOutput{remaining: 16 * 1024 * 1024}
	command.Stdout = &output
	command.WaitDelay = time.Second
	err := command.Run()
	return output.buffer.Bytes(), err
}

type limitedOutput struct {
	buffer    bytes.Buffer
	remaining int
}

func (o *limitedOutput) Write(data []byte) (int, error) {
	if len(data) > o.remaining {
		return 0, errors.New("inventory command response exceeded limit")
	}
	o.remaining -= len(data)
	return o.buffer.Write(data)
}

func lxcInventory(output, hostname string) ([]Resource, error) {
	var resources []Resource
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		stateAt := strings.LastIndexAny(line, " \t")
		if stateAt < 1 {
			return nil, errors.New("unexpected lxc-ls output")
		}
		name := strings.TrimSpace(line[:stateAt])
		state := line[stateAt+1:]
		if name == "NAME" && state == "STATE" {
			continue
		}
		status := "unknown"
		switch state {
		case "RUNNING":
			status = "running"
		case "STOPPED":
			status = "stopped"
		case "FROZEN", "FREEZING":
			status = "suspended"
		case "STOPPING", "ABORTING":
			status = "stopping"
		}
		resources = append(resources, Resource{Kind: "container", ExternalID: name, Name: name, Node: hostname, Status: status})
	}
	return resources, nil
}

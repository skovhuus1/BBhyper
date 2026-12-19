package agent

import (
	"encoding/base64"
	"errors"
	"math"
	"regexp"
	"strings"
	"unicode"

	"virtualization-platform/backup-engine"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/container-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
	"virtualization-platform/update-engine"
)

const ProtocolVersion = 1

type Runtime struct {
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
}

type FanReading struct {
	Name  string `json:"name"`
	RPM   *int64 `json:"rpm,omitempty"`
	Fault bool   `json:"fault,omitempty"`
	Alarm bool   `json:"alarm,omitempty"`
}

type ThermalSensor struct {
	Name         string `json:"name"`
	Label        string `json:"label,omitempty"`
	MilliCelsius *int64 `json:"milliCelsius,omitempty"`
	Fault        *bool  `json:"fault,omitempty"`
	Alarm        *bool  `json:"alarm,omitempty"`
}

type PowerSensor struct {
	Name       string `json:"name"`
	Label      string `json:"label,omitempty"`
	Microwatts *int64 `json:"microwatts,omitempty"`
	Alarm      *bool  `json:"alarm,omitempty"`
}

type SupplyHealth struct {
	Name    string `json:"name"`
	Present *bool  `json:"present,omitempty"`
	Health  string `json:"health,omitempty"`
	Model   string `json:"model,omitempty"`
	Serial  string `json:"serial,omitempty"`
}

// Only explicit Linux fault states can raise or clear a health incident.
// An absent module says nothing about the health of its replacement.
func (s SupplyHealth) Failure() *bool {
	if s.Present != nil && !*s.Present {
		return nil
	}
	switch s.Health {
	case "Good":
		return new(false)
	case "Overheat", "Dead", "Over voltage", "Under voltage", "Unspecified failure", "Watchdog timer expire", "Safety timer expire", "Over current", "Blown fuse", "Hot":
		return new(true)
	}
	return nil
}

type MainsReading struct {
	Model  string `json:"model,omitempty"`
	Serial string `json:"serial,omitempty"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

const maxHardwareReadings = 64

type MemoryErrors struct {
	Name        string `json:"name"`
	Corrected   *int64 `json:"corrected,omitempty"`
	Uncorrected *int64 `json:"uncorrected,omitempty"`
}

type RAIDReading struct {
	State    string          `json:"state,omitempty"`
	Name     string          `json:"name"`
	Level    string          `json:"level"`
	Degraded int64           `json:"degraded"`
	Members  map[string]bool `json:"memberFaults,omitempty"`
}

type HostHardware struct {
	Supplies       []SupplyHealth  `json:"supplies,omitempty"`
	Temperatures   []ThermalSensor `json:"temperatures,omitempty"`
	Power          []PowerSensor   `json:"power,omitempty"`
	MemoryErrors   []MemoryErrors  `json:"memoryErrors,omitempty"`
	RAID           []RAIDReading   `json:"raid,omitempty"`
	Fans           []FanReading    `json:"fans,omitempty"`
	Mains          []MainsReading  `json:"mains,omitempty"`
	Model          string          `json:"model,omitempty"`
	Serial         string          `json:"serial,omitempty"`
	UptimeSeconds  int64           `json:"uptimeSeconds,omitempty"`
	CPUTemperature *float64        `json:"cpuTemperature,omitempty"`
}

func (h HostHardware) valid() bool {
	if len(h.MemoryErrors) > maxHardwareReadings || len(h.RAID) > maxHardwareReadings {
		return false
	}
	for _, mc := range h.MemoryErrors {
		if !validLabel(mc.Name, 64) || (mc.Corrected == nil && mc.Uncorrected == nil) ||
			(mc.Corrected != nil && (*mc.Corrected < 0 || *mc.Corrected > 1<<53-1)) ||
			(mc.Uncorrected != nil && (*mc.Uncorrected < 0 || *mc.Uncorrected > 1<<53-1)) {
			return false
		}
	}
	for _, array := range h.RAID {
		if array.State != "" && (array.Degraded != 0 || array.State != "optimal" && array.State != "degraded" && array.State != "offline") {
			return false
		}
		if !validLabel(array.Name, 64) || !validLabel(array.Level, 64) || array.Degraded < 0 || array.Degraded > 65535 ||
			len(array.Members) > maxHardwareReadings {
			return false
		}
		for name := range array.Members {
			if !validLabel(name, 128) {
				return false
			}
		}
	}
	if len(h.Temperatures) > maxHardwareReadings {
		return false
	}
	thermalNames := map[string]bool{}
	for _, v := range h.Temperatures {
		if !validLabel(v.Name, 128) || thermalNames[v.Name] || v.Label != "" && !validLabel(v.Label, 128) || v.MilliCelsius == nil && v.Alarm == nil && v.Fault == nil ||
			v.MilliCelsius != nil && (*v.MilliCelsius < -50000 || *v.MilliCelsius > 150000 || v.Fault != nil && *v.Fault) {
			return false
		}
		thermalNames[v.Name] = true
	}
	if len(h.Power) > maxHardwareReadings || len(h.Fans) > maxHardwareReadings || len(h.Mains) > maxHardwareReadings {
		return false
	}
	for _, fan := range h.Fans {
		if !validLabel(fan.Name, 128) || (fan.RPM == nil && !fan.Fault && !fan.Alarm) ||
			(fan.RPM != nil && (fan.Fault || *fan.RPM < 0 || *fan.RPM > 1_000_000)) {
			return false
		}
	}
	seen := map[string]bool{}
	for _, sensor := range h.Power {
		if !validLabel(sensor.Name, 128) || seen[sensor.Name] || sensor.Label != "" && !validLabel(sensor.Label, 128) || sensor.Microwatts == nil && sensor.Alarm == nil || sensor.Microwatts != nil && (*sensor.Microwatts < 0 || *sensor.Microwatts > 1<<53-1) {
			return false
		}
		seen[sensor.Name] = true
	}
	if len(h.Supplies) > maxHardwareReadings {
		return false
	}
	supplyNames := map[string]bool{}
	for _, v := range h.Supplies {
		if !validLabel(v.Name, 128) || supplyNames[v.Name] || v.Model != "" && !validLabel(v.Model, 128) || v.Serial != "" && !validLabel(v.Serial, 128) || v.Health != "" && v.Failure() == nil || v.Health == "" && v.Present == nil {
			return false
		}
		supplyNames[v.Name] = true
	}
	for _, supply := range h.Mains {
		if !validLabel(supply.Name, 128) || supply.Model != "" && !validLabel(supply.Model, 128) || supply.Serial != "" && !validLabel(supply.Serial, 128) {
			return false
		}
	}
	return (h.Model == "" || validLabel(h.Model, 160)) && (h.Serial == "" || validLabel(h.Serial, 160)) &&
		h.UptimeSeconds >= 0 && h.UptimeSeconds <= 10_000_000_000 &&
		(h.CPUTemperature == nil || *h.CPUTemperature >= -50 && *h.CPUTemperature <= 150)
}

type Capabilities struct {
	HostHardware          *HostHardware           `json:"hostHardware,omitempty"`
	InstallationRole      string                  `json:"installationRole,omitempty"`
	BootUpdates           bool                    `json:"bootUpdates,omitempty"`
	BootReboot            bool                    `json:"bootReboot,omitempty"`
	HostConsole           bool                    `json:"hostConsole,omitempty"`
	HostRestartBootID     string                  `json:"hostRestartBootId,omitempty"`
	VMFinishInstallation  bool                    `json:"vmFinishInstallation,omitempty"`
	UbuntuStaticNetwork   bool                    `json:"ubuntuStaticNetwork,omitempty"`
	UbuntuAutoinstall     bool                    `json:"ubuntuAutoinstall,omitempty"`
	CatalogVM             bool                    `json:"catalogVM,omitempty"`
	ISOImport             bool                    `json:"isoImport,omitempty"`
	ISOUpload             bool                    `json:"isoUpload,omitempty"`
	ISOURL                bool                    `json:"isoUrl,omitempty"`
	ISOSHA512             bool                    `json:"isoSha512,omitempty"`
	ISOPublisherSignature bool                    `json:"isoPublisherSignature,omitempty"`
	ISOPublisherSigners   []string                `json:"isoPublisherSigners,omitempty"`
	ISODelete             bool                    `json:"isoDelete,omitempty"`
	ISOLibrary            bool                    `json:"isoLibrary,omitempty"`
	LocalISOStores        []storage.LocalISOStore `json:"localIsoStores,omitempty"`
	ISOShared             bool                    `json:"isoShared,omitempty"`
	ISOPeer               bool                    `json:"isoPeer,omitempty"`
	VMCreate              bool                    `json:"vmCreate,omitempty"`
	VMCreateSATA          bool                    `json:"vmCreateSATA,omitempty"`
	VMModernCPU           bool                    `json:"vmModernCPU,omitempty"`
	VMImportModernCPU     bool                    `json:"vmImportModernCPU,omitempty"`
	VMPower               bool                    `json:"vmPower,omitempty"`
	VMEdit                bool                    `json:"vmEdit,omitempty"`
	VMDiskResize          bool                    `json:"vmDiskResize,omitempty"`
	VMDiskLimits          bool                    `json:"vmDiskLimits,omitempty"`
	VMDelete              bool                    `json:"vmDelete,omitempty"`
	PortGroups            []network.PortGroup     `json:"portGroups,omitempty"`
	GuestInternetIssue    string                  `json:"guestInternetIssue,omitempty"`
	PortGroupManagement   bool                    `json:"portGroupManagement,omitempty"`
	PortGroupLifecycle    bool                    `json:"portGroupLifecycle,omitempty"`
	SharedPortGroups      bool                    `json:"sharedPortGroups,omitempty"`
	GuestUplinkManagement bool                    `json:"guestUplinkManagement,omitempty"`
	GuestLANUplink        bool                    `json:"guestLANUplink,omitempty"`
	DefaultLANVLAN        uint16                  `json:"defaultLANVlan,omitempty"`
	DefaultLANUntagged    bool                    `json:"defaultLANUntagged,omitempty"`
	DefaultLANLinkUp      bool                    `json:"defaultLANLinkUp,omitempty"`
	PortMirroring         bool                    `json:"portMirroring,omitempty"`
	VXLANManagement       bool                    `json:"vxlanManagement,omitempty"`
	VXLANMonitoring       bool                    `json:"vxlanMonitoring,omitempty"`
	ISOMedia              []string                `json:"isoMedia,omitempty"`
	KVMDevice             bool                    `json:"kvmDevice"`
	QEMU                  Runtime                 `json:"qemu"`
	LXC                   Runtime                 `json:"lxc"`
	ContainerManagement   bool                    `json:"containerManagement,omitempty"`
	ContainerTemplates    []string                `json:"containerTemplates,omitempty"`
	Storage               Runtime                 `json:"storage"`

	ZFS          *storage.ZFSInventory       `json:"zfs,omitempty"`
	StorageLinks []storage.StorageLink       `json:"storageLinks,omitempty"`
	Multipath    *storage.MultipathInventory `json:"multipath,omitempty"`

	GuestFirmware             compute.GuestFirmwareSupport       `json:"guestFirmware,omitzero"`
	VMGuestAgent              bool                               `json:"vmGuestAgent,omitempty"`
	VMObservedIPs             bool                               `json:"vmObservedNetworkAddresses,omitempty"`
	VMBootOrder               bool                               `json:"vmBootOrder,omitempty"`
	VMProtection              bool                               `json:"vmProtection,omitempty"`
	VMNetworkRate             bool                               `json:"vmNetworkRate,omitempty"`
	VMNetworkHotplug          bool                               `json:"vmNetworkHotplug,omitempty"`
	VMMultipleNetworkAdapters bool                               `json:"vmMultipleNetworkAdapters,omitempty"`
	VMGuestPolicy             bool                               `json:"vmGuestPolicy,omitempty"`
	VMNetworkPriority         bool                               `json:"vmNetworkPriority,omitempty"`
	VMCPUTopology             bool                               `json:"vmCpuTopology,omitempty"`
	VMCPUPolicy               bool                               `json:"vmCpuPolicy,omitempty"`
	VMStartPolicy             bool                               `json:"vmStartPolicy,omitempty"`
	VMStartDependencies       bool                               `json:"vmStartDependencies,omitempty"`
	VMNICModels               []compute.VMNICModel               `json:"vmNicModels,omitempty"`
	VMNestedVirtualization    compute.NestedVirtualizationStatus `json:"vmNestedVirtualization,omitempty"`
	VMMemoryBalloon           bool                               `json:"vmMemoryBalloon,omitempty"`
	VMMemoryHotplug           bool                               `json:"vmMemoryHotplug,omitempty"`
	VMDataDisks               bool                               `json:"vmDataDisks,omitempty"`
	VMDataDiskConnection      bool                               `json:"vmDataDiskConnection,omitempty"`
	VMDataDiskTransfer        bool                               `json:"vmDataDiskTransfer,omitempty"`
	VMDataDiskRemoval         bool                               `json:"vmDataDiskRemoval,omitempty"`
	VMDataDiskResize          bool                               `json:"vmDataDiskResize,omitempty"`
	VMMountedSystemDisk       bool                               `json:"vmMountedSystemDisk,omitempty"`
	VMDataStores              []backup.LocalBackupStorage        `json:"vmDataStores,omitempty"`
	VMHostStorage             *VMHostStorage                     `json:"vmHostStorage,omitempty"`
	LocalDatastoreManagement  bool                               `json:"localDatastoreManagement,omitempty"`
	VMCPUHotplug              bool                               `json:"vmCpuHotplug,omitempty"`
	RecoveryDiskInventory     bool                               `json:"recoveryDiskInventory,omitempty"`
	RecoveryDiskAnalysis      bool                               `json:"recoveryDiskAnalysis,omitempty"`
	RecoveryDiskFileBrowse    bool                               `json:"recoveryDiskFileBrowse,omitempty"`
	RecoveryDiskFileDownload  bool                               `json:"recoveryDiskFileDownload,omitempty"`
	BackupFileRecovery        bool                               `json:"backupFileRecovery,omitempty"`
	BackupFileRecoveryOffsite bool                               `json:"backupFileRecoveryOffsite,omitempty"`
	BackupMount               bool                               `json:"backupMount,omitempty"`
	RecoveryDiskImport        bool                               `json:"recoveryDiskImport,omitempty"`
	VMBackupTracking          bool                               `json:"vmBackupTracking,omitempty"`
	VMDocker                  bool                               `json:"vmDocker,omitempty"`
	VMCloudInit               bool                               `json:"vmCloudInit,omitempty"`
	VMDiskImport              bool                               `json:"vmDiskImport,omitempty"`
	VMMountedDiskImport       bool                               `json:"vmMountedDiskImport,omitempty"`
	VMPackageImport           bool                               `json:"vmPackageImport,omitempty"`
	VMXVAImport               bool                               `json:"vmXvaImport,omitempty"`
	VMExport                  bool                               `json:"vmExport,omitempty"`
	VMFileStorageMove         bool                               `json:"vmFileStorageMove,omitempty"`
	VMMixedStorageMove        bool                               `json:"vmMixedStorageMove,omitempty"`
	VMStorageMove             bool                               `json:"vmStorageMove,omitempty"`
	VMLocalReplication        bool                               `json:"vmLocalReplication,omitempty"`
	VMQCOW2Replication        bool                               `json:"vmQcow2Replication,omitempty"`
	VMLiveQCOW2Replication    bool                               `json:"vmLiveQcow2Replication,omitempty"`
	VMQCOW2ReplicaPeer        bool                               `json:"vmQcow2ReplicaPeer,omitempty"`
	VMStorageLiveMove         bool                               `json:"vmStorageLiveMove,omitempty"`
	VMLiveBackup              bool                               `json:"vmLiveBackup,omitempty"`
	VMBackup                  bool                               `json:"vmBackup,omitempty"`
	VMFilesystemSnapshots     bool                               `json:"vmFilesystemSnapshots,omitempty"`
	VMSnapshotReplace         bool                               `json:"vmFilesystemSnapshotReplace,omitempty"`
	VMSnapshotRestore         bool                               `json:"vmFilesystemSnapshotRestore,omitempty"`
	VMRestore                 bool                               `json:"vmRestore,omitempty"`
	VMRestoreNetworkMapping   bool                               `json:"vmRestoreNetworkMapping,omitempty"`
	VMRestoreOffsite          bool                               `json:"vmRestoreOffsite,omitempty"`
	VMRestoreReplacementZFS   bool                               `json:"vmRestoreReplacementZfs,omitempty"`
	VMRestoreMountedReplace   bool                               `json:"vmRestoreMountedReplace,omitempty"`
	VMRestoreReplacement      bool                               `json:"vmRestoreReplacement,omitempty"`
	VMRestoreZFS              bool                               `json:"vmRestoreZfs,omitempty"`
	VMRestoreDataStores       []backup.LocalBackupStorage        `json:"vmRestoreDataStores,omitempty"`
	BackupDiskRestore         bool                               `json:"backupDiskRestore,omitempty"`
	BackupDiskRestoreStorage  bool                               `json:"backupDiskRestoreStorage,omitempty"`
	BackupDiskRestoreOffsite  bool                               `json:"backupDiskRestoreOffsite,omitempty"`
	VMBackupCheck             bool                               `json:"vmBackupCheck,omitempty"`
	VMReplicaRestoreCheck     bool                               `json:"vmReplicaRestoreCheck,omitempty"`
	VMReplicaNetworkExercise  bool                               `json:"vmReplicaNetworkExercise,omitempty"`
	VMReplicaExerciseStream   bool                               `json:"vmReplicaExerciseParticipant,omitempty"`
	VMBackupCheckSchedule     bool                               `json:"vmBackupCheckSchedule,omitempty"`
	VMBackupRemoteCheck       bool                               `json:"vmBackupRemoteCheck,omitempty"`
	VMBackupOffsiteVerify     bool                               `json:"vmBackupOffsiteVerify,omitempty"`
	VMBackupRetention         bool                               `json:"vmBackupRetention,omitempty"`
	VMBackupCopy              bool                               `json:"vmBackupCopy,omitempty"`
	VMExportImport            bool                               `json:"vmExportImport,omitempty"`
	VMImportTransfer          bool                               `json:"vmImportTransfer,omitempty"`
}

type Resource struct {
	Kind                      string                     `json:"kind"`
	ExternalID                string                     `json:"externalId"`
	Name                      string                     `json:"name"`
	Node                      string                     `json:"node,omitempty"`
	Status                    string                     `json:"status"`
	CPUCapacity               *float64                   `json:"cpuCapacity,omitempty"`
	MemoryBytes               *int64                     `json:"memoryBytes,omitempty"`
	TotalMemory               *int64                     `json:"totalMemory,omitempty"`
	MemoryBalloon             compute.MemoryBalloon      `json:"memoryBalloon,omitzero"`
	MemoryActualBytes         uint64                     `json:"memoryActualBytes,omitempty"`
	MemoryHotplug             compute.MemoryHotplug      `json:"memoryHotplug,omitzero"`
	InstalledMemoryMiB        uint64                     `json:"installedMemoryMiB,omitempty"`
	CPUHotplugCapacity        uint                       `json:"cpuHotplugCapacity,omitempty"`
	ActualVCPUs               uint                       `json:"actualVcpus,omitempty"`
	MemoryPressure            *float64                   `json:"memoryPressure,omitempty"`
	DiskBytes                 *int64                     `json:"diskBytes,omitempty"`
	TotalDisk                 *int64                     `json:"totalDisk,omitempty"`
	DiskAllocatedBytes        *int64                     `json:"diskAllocatedBytes,omitempty"`
	DataDisks                 []VMDataDiskResource       `json:"dataDisks,omitempty"`
	DataDiskController        bool                       `json:"dataDiskController,omitempty"`
	Clustered                 bool                       `json:"clustered,omitempty"`
	SystemDiskDiscard         *bool                      `json:"systemDiskDiscard,omitempty"`
	SystemDiskBus             string                     `json:"systemDiskBus,omitempty"`
	ISO                       string                     `json:"iso,omitempty"`
	ISOStorageID              string                     `json:"isoStorageId,omitempty"`
	ExternalISO               compute.ExternalISO        `json:"externalISO,omitzero"`
	ISOSHA256                 string                     `json:"isoSha256,omitempty"`
	ISOTemporary              bool                       `json:"isoTemporary,omitempty"`
	InstallationFinished      bool                       `json:"installationFinished,omitempty"`
	ISOCanPin                 bool                       `json:"isoCanPin,omitempty"`
	UbuntuInstallPhase        string                     `json:"ubuntuInstallPhase,omitempty"`
	NetworkVLAN               uint16                     `json:"networkVlan,omitempty"`
	AdditionalNetworkAdapters []VMNetworkAdapterResource `json:"additionalNetworkAdapters,omitempty"`
	NetworkHotplug            bool                       `json:"networkHotplug,omitempty"`
	NetworkGeneration         string                     `json:"networkGeneration,omitempty"`
	NetworkEgressKBps         uint32                     `json:"networkEgressKBps,omitempty"`
	NetworkMTU                int                        `json:"networkMtu,omitempty"`
	GuestPolicy               network.GuestPolicy        `json:"guestPolicy,omitzero"`
	GuestPolicyActive         *bool                      `json:"guestPolicyActive,omitempty"`
	NICModel                  compute.VMNICModel         `json:"nicModel,omitempty"`
	PCIReservation            *compute.PCIObservation    `json:"pciReservation,omitempty"`
	NestedVirtualization      bool                       `json:"nestedVirtualization,omitempty"`
	ModernCPU                 *bool                      `json:"modernCPU,omitempty"`
	NetworkLinkUp             *bool                      `json:"networkLinkUp,omitempty"`
	NetworkObservedIPs        []string                   `json:"networkObservedIps,omitempty"`
	Paused                    bool                       `json:"paused,omitempty"`
	ConfigurationRevision     string                     `json:"configurationRevision,omitempty"`
	DiskLimits                compute.DiskLimits         `json:"diskLimits,omitzero"`
	ContainerManaged          bool                       `json:"containerManaged,omitempty"`
	ContainerPrivileged       bool                       `json:"containerPrivileged,omitempty"`
	Metrics                   *MetricCounters            `json:"metrics,omitempty"`

	GuestFirmware         compute.GuestFirmware             `json:"guestFirmware,omitzero"`
	DockerHost            bool                              `json:"dockerHost,omitempty"`
	GuestAgentEnabled     bool                              `json:"guestAgentEnabled,omitempty"`
	CPUTopology           compute.CPUTopology               `json:"cpuTopology,omitzero"`
	CPUPolicy             compute.CPUPolicy                 `json:"cpuPolicy,omitzero"`
	StartPolicy           compute.VMStartPolicy             `json:"startPolicy,omitzero"`
	BootOrder             compute.BootOrder                 `json:"bootOrder,omitempty"`
	Protection            compute.VMProtection              `json:"protection,omitzero"`
	StoragePolicy         compute.StoragePolicyAssignment   `json:"storagePolicy,omitzero"`
	SystemDiskZFSPoolGUID string                            `json:"systemDiskZfsPoolGuid,omitempty"`
	SystemDiskStorageID   string                            `json:"systemDiskStorageId,omitempty"`
	SystemDiskUnavailable bool                              `json:"systemDiskUnavailable,omitempty"`
	SystemDiskBacking     *storage.BlockBacking             `json:"systemDiskBacking,omitempty"`
	SystemDiskSnapshots   *storage.DiskSnapshotDependencies `json:"systemDiskSnapshots,omitempty"`
	QCOW2LiveEligible     bool                              `json:"qcow2LiveEligible,omitempty"`
	StorageBacking        *storage.BlockBacking             `json:"storageBacking,omitempty"`
	StorageFilesystem     string                            `json:"storageFilesystem,omitempty"`
	StorageVMStoreID      string                            `json:"storageVMStoreId,omitempty"`
	StorageFreeBytes      *int64                            `json:"storageFreeBytes,omitempty"`
	StorageFault          string                            `json:"storageFault,omitempty"`
}

type VMNetworkAdapterResource struct {
	compute.VMNetworkAdapter
	MACAddress   string   `json:"macAddress"`
	MTU          int      `json:"mtu,omitempty"`
	LinkUp       *bool    `json:"linkUp,omitempty"`
	PolicyActive *bool    `json:"policyActive,omitempty"`
	ObservedIPs  []string `json:"observedIps,omitempty"`
}

type VMDataDiskResource struct {
	compute.VMDataDisk
	Attached             bool                              `json:"attached,omitempty"`
	Backing              *storage.BlockBacking             `json:"backing,omitempty"`
	AllocatedBytes       *int64                            `json:"allocatedBytes,omitempty"`
	SnapshotDependencies *storage.DiskSnapshotDependencies `json:"snapshotDependencies,omitempty"`
}

func validDataDiskResources(resource Resource) bool {
	if len(resource.DataDisks) == 0 {
		return true
	}
	if !resource.DataDiskController || resource.Clustered {
		return false
	}
	var disks compute.VMDataDisks
	var last uint8
	for _, disk := range resource.DataDisks {
		if !disk.Valid() || disk.Slot <= last || disk.Attached && resource.Status != "running" && !resource.Paused ||
			disk.Backing != nil && !disk.Backing.Valid() || disk.AllocatedBytes != nil && *disk.AllocatedBytes < 0 ||
			disk.SnapshotDependencies != nil && !disk.SnapshotDependencies.Valid(false) {
			return false
		}
		disks[disk.Slot-1] = disk.VMDataDisk
		last = disk.Slot
	}
	return disks.Valid(resource.ExternalID)
}

type Snapshot struct {
	QuorumState string `json:"quorumState,omitempty"`
	// Set by the authenticated client, never by the remote inventory payload.
	AgentCertificateExpiresUnix int64                       `json:"-"`
	Protocol                    int                         `json:"protocol"`
	AgentID                     string                      `json:"agentId"`
	SystemUUID                  string                      `json:"systemUuid,omitempty"`
	Hostname                    string                      `json:"hostname"`
	Version                     string                      `json:"version"`
	Kernel                      string                      `json:"kernel"`
	Capabilities                Capabilities                `json:"capabilities"`
	Resources                   []Resource                  `json:"resources"`
	Disks                       *DiskInventory              `json:"disks,omitempty"`
	StorageInventoryIncomplete  bool                        `json:"storageInventoryIncomplete,omitempty"`
	UpdateInstall               *update.NodeInstallReceipt  `json:"updateInstall,omitempty"`
	UpdateBoot                  *update.BootNodeObservation `json:"updateBoot,omitempty"`
	HostRestart                 *update.HostRestartReceipt  `json:"hostRestart,omitempty"`
	HAFailovers                 *cluster.HAEventPage        `json:"haFailovers,omitempty"`
}

var (
	ErrProtocol          = errors.New("invalid BBhyper host inventory")
	identifier           = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	publisherFingerprint = regexp.MustCompile(`^[0-9A-F]{40}$`)
)

func ValidID(value string) bool { return identifier.MatchString(value) }

func ValidToken(value string) bool {
	if len(value) != 43 {
		return false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(value)
	defer clear(decoded)
	return err == nil && len(decoded) == 32
}

func (s Snapshot) Validate() error {
	switch s.QuorumState {
	case "", cluster.QuorumUnconfigured, cluster.QuorumConfigurationError, cluster.QuorumUnavailable, cluster.QuorumAuthorizationDisabled, cluster.QuorumConfirmed:
	default:
		return ErrProtocol
	}
	if s.Protocol != ProtocolVersion || !ValidID(s.AgentID) || !validLabel(s.Hostname, 253) ||
		!validLabel(s.Version, 64) || !validLabel(s.Kernel, 160) || s.Resources == nil || (s.SystemUUID != "" && !ValidID(s.SystemUUID)) {
		return ErrProtocol
	}
	if receipt := s.UpdateInstall; receipt != nil && (!receipt.Valid() || receipt.Version != s.Version) {
		return ErrProtocol
	}
	if s.HAFailovers != nil && !s.HAFailovers.Valid(s.AgentID, cluster.HAEventCursor{}) {
		return ErrProtocol
	}
	if hardware := s.Capabilities.HostHardware; hardware != nil && !hardware.valid() {
		return ErrProtocol
	}
	if s.Disks != nil && !s.Disks.valid() {
		return ErrProtocol
	}
	if zfs := s.Capabilities.ZFS; zfs != nil && !zfs.Valid() {
		return ErrProtocol
	}
	if len(s.Capabilities.StorageLinks) > 32 {
		return errors.New("too many storage links")
	}
	seenLinks := map[string]bool{}
	for _, link := range s.Capabilities.StorageLinks {
		if !link.Valid() || seenLinks[link.Name] {
			return errors.New("invalid storage link")
		}
		seenLinks[link.Name] = true
	}
	if multipath := s.Capabilities.Multipath; multipath != nil && !multipath.Valid() {
		return ErrProtocol
	}
	if s.UpdateBoot != nil && (!s.Capabilities.BootUpdates || !s.UpdateBoot.Valid()) {
		return ErrProtocol
	}
	if s.Capabilities.BootReboot && !s.Capabilities.BootUpdates {
		return ErrProtocol
	}
	bootID := s.Capabilities.HostRestartBootID
	if bootID != "" && !ValidID(bootID) {
		return ErrProtocol
	}
	if receipt := s.HostRestart; receipt != nil && (bootID == "" || !receipt.Valid() ||
		(receipt.State == "completed" && receipt.NewBootID != bootID)) {
		return ErrProtocol
	}
	if (s.Capabilities.VMCreate || s.Capabilities.VMPower || s.Capabilities.VMEdit || s.Capabilities.VMDiskResize ||
		s.Capabilities.VMDiskLimits || s.Capabilities.VMDelete) && !s.Capabilities.QEMU.Available {
		return ErrProtocol
	}
	if (s.Capabilities.VMFinishInstallation || s.Capabilities.VMCreateSATA || s.Capabilities.VMModernCPU) && !s.Capabilities.VMCreate {
		return ErrProtocol
	}
	if s.Capabilities.VMSnapshotReplace && !s.Capabilities.VMSnapshotRestore {
		return ErrProtocol
	}
	if (s.Capabilities.VMDiskImport || s.Capabilities.VMExport || s.Capabilities.VMBackup || s.Capabilities.VMRestore ||
		s.Capabilities.VMSnapshotRestore || s.Capabilities.VMBackupCheck || s.Capabilities.VMReplicaRestoreCheck ||
		s.Capabilities.VMReplicaNetworkExercise) && !s.Capabilities.VMCreate {
		return ErrProtocol
	}
	if s.Capabilities.VMReplicaExerciseStream && !s.Capabilities.VMReplicaNetworkExercise {
		return ErrProtocol
	}
	if s.Capabilities.VMFilesystemSnapshots && (!s.Capabilities.VMCreate || !s.Capabilities.VMGuestAgent) {
		return ErrProtocol
	}
	if (s.Capabilities.VMBackupTracking || s.Capabilities.VMLiveBackup) && !s.Capabilities.VMBackup {
		return ErrProtocol
	}
	if s.Capabilities.VMStorageMove && (!s.Capabilities.VMCreate || s.Capabilities.ZFS == nil || !s.Capabilities.ZFS.Datasets) {
		return ErrProtocol
	}
	if s.Capabilities.VMLocalReplication && (!s.Capabilities.VMCreate || s.Capabilities.ZFS == nil || !s.Capabilities.ZFS.Datasets) {
		return ErrProtocol
	}
	if s.Capabilities.VMQCOW2Replication && (!s.Capabilities.VMCreate || !s.Capabilities.VMDataDisks) {
		return ErrProtocol
	}
	if s.Capabilities.VMLiveQCOW2Replication && !s.Capabilities.VMQCOW2Replication {
		return ErrProtocol
	}
	if s.Capabilities.VMQCOW2ReplicaPeer && (!s.Capabilities.VMQCOW2Replication || len(s.Capabilities.VMDataStores) == 0) {
		return ErrProtocol
	}
	if s.Capabilities.VMFileStorageMove && (!s.Capabilities.VMCreate || !s.Capabilities.VMMountedSystemDisk || len(s.Capabilities.VMDataStores) == 0) {
		return ErrProtocol
	}
	if s.Capabilities.VMMixedStorageMove && !s.Capabilities.VMStorageMove {
		return ErrProtocol
	}
	if s.Capabilities.VMStorageLiveMove && !s.Capabilities.VMStorageMove {
		return ErrProtocol
	}
	if (s.Capabilities.VMBackupCheckSchedule || s.Capabilities.VMBackupRemoteCheck) && !s.Capabilities.VMBackupCheck {
		return ErrProtocol
	}
	if (s.Capabilities.RecoveryDiskAnalysis || s.Capabilities.RecoveryDiskFileBrowse) && !s.Capabilities.RecoveryDiskInventory ||
		s.Capabilities.RecoveryDiskFileDownload && !s.Capabilities.RecoveryDiskFileBrowse ||
		s.Capabilities.RecoveryDiskImport && (!s.Capabilities.RecoveryDiskInventory || !s.Capabilities.VMDiskImport) {
		return ErrProtocol
	}
	if s.Capabilities.VMMountedDiskImport && (!s.Capabilities.VMDiskImport || !s.Capabilities.VMMountedSystemDisk) {
		return ErrProtocol
	}
	if s.Capabilities.VMImportModernCPU && (!s.Capabilities.VMDiskImport || !s.Capabilities.VMModernCPU) {
		return ErrProtocol
	}
	if (s.Capabilities.VMPackageImport || s.Capabilities.VMCloudInit) && !s.Capabilities.VMDiskImport {
		return ErrProtocol
	}
	if s.Capabilities.VMXVAImport && !s.Capabilities.VMPackageImport {
		return ErrProtocol
	}
	if s.Capabilities.VMExportImport && (!s.Capabilities.VMPackageImport || !s.Capabilities.VMExport) {
		return ErrProtocol
	}
	if s.Capabilities.VMImportTransfer && !s.Capabilities.VMPackageImport {
		return ErrProtocol
	}
	if (s.Capabilities.GuestFirmware != (compute.GuestFirmwareSupport{}) && !s.Capabilities.VMCreate) ||
		(s.Capabilities.GuestFirmware.SecureBoot && !s.Capabilities.GuestFirmware.UEFI) {
		return ErrProtocol
	}
	if (s.Capabilities.ContainerManagement && !s.Capabilities.LXC.Available) ||
		(len(s.Capabilities.ContainerTemplates) > 0 && !s.Capabilities.ContainerManagement) ||
		len(s.Capabilities.ContainerTemplates) > container.MaxTemplates {
		return ErrProtocol
	}
	templates := make(map[string]bool, len(s.Capabilities.ContainerTemplates))
	for _, key := range s.Capabilities.ContainerTemplates {
		if !container.ValidTemplate(key) || templates[key] {
			return ErrProtocol
		}
		templates[key] = true
	}
	if s.Capabilities.UbuntuStaticNetwork && !s.Capabilities.UbuntuAutoinstall {
		return ErrProtocol
	}
	if s.Capabilities.UbuntuAutoinstall && (!s.Capabilities.VMFinishInstallation || !s.Capabilities.KVMDevice) {
		return ErrProtocol
	}
	if s.Capabilities.CatalogVM && (!s.Capabilities.VMCreate || !s.Capabilities.ISOImport) {
		return ErrProtocol
	}
	if (s.Capabilities.ISOUpload || s.Capabilities.ISOURL || s.Capabilities.ISOSHA512 || s.Capabilities.ISOPublisherSignature) && !s.Capabilities.ISOImport {
		return ErrProtocol
	}
	if len(s.Capabilities.ISOPublisherSigners) > 16 || len(s.Capabilities.ISOPublisherSigners) > 0 && !s.Capabilities.ISOPublisherSignature {
		return ErrProtocol
	}
	signers := make(map[string]bool, len(s.Capabilities.ISOPublisherSigners))
	for _, signer := range s.Capabilities.ISOPublisherSigners {
		if !publisherFingerprint.MatchString(signer) || signers[signer] {
			return ErrProtocol
		}
		signers[signer] = true
	}
	if s.Capabilities.ISODelete && (!s.Capabilities.ISOLibrary || !s.Capabilities.ISOImport) {
		return ErrProtocol
	}
	isoStores := make(map[string]bool, len(s.Capabilities.LocalISOStores))
	for _, store := range s.Capabilities.LocalISOStores {
		if !s.Capabilities.ISOImport || !store.Valid() || isoStores[store.ID] {
			return ErrProtocol
		}
		isoStores[store.ID] = true
	}
	if s.Capabilities.ISOLibrary && !s.Capabilities.VMCreate && !s.Capabilities.ISOShared && !s.Capabilities.ISOPeer {
		return ErrProtocol
	}
	if (s.Capabilities.ISOShared || s.Capabilities.ISOPeer) && !s.Capabilities.ISOLibrary {
		return ErrProtocol
	}
	if len(s.Capabilities.ISOMedia) > 0 && !s.Capabilities.VMCreate {
		return ErrProtocol
	}
	if (s.Capabilities.VXLANMonitoring && !s.Capabilities.VXLANManagement) ||
		(s.Capabilities.VXLANManagement && !s.Capabilities.PortGroupLifecycle) ||
		(s.Capabilities.PortGroupLifecycle && !s.Capabilities.PortGroupManagement) ||
		(s.Capabilities.SharedPortGroups && !s.Capabilities.PortGroupLifecycle) ||
		(s.Capabilities.PortMirroring && !s.Capabilities.PortGroupManagement) ||
		(s.Capabilities.GuestUplinkManagement && !s.Capabilities.PortGroupLifecycle) ||
		(s.Capabilities.GuestLANUplink && !s.Capabilities.GuestUplinkManagement) ||
		(s.Capabilities.PortGroupManagement && len(s.Capabilities.PortGroups) == 0) || len(s.Capabilities.PortGroups) > network.MaxVLAN ||
		(len(s.Capabilities.PortGroups) > 0 && !s.Capabilities.VMCreate) {
		return ErrProtocol
	}
	if len(s.Capabilities.VMNICModels) > 0 && !s.Capabilities.VMEdit {
		return ErrProtocol
	}
	if s.Capabilities.VMMultipleNetworkAdapters && (!s.Capabilities.VMEdit || len(s.Capabilities.PortGroups) == 0) {
		return ErrProtocol
	}
	dataStores := make(map[string]bool, len(s.Capabilities.VMDataStores))
	if space := s.Capabilities.VMHostStorage; space != nil && (!s.Capabilities.VMCreate || !space.valid()) {
		return ErrProtocol
	}
	if s.Capabilities.VMMountedSystemDisk && (!s.Capabilities.VMCreate || len(s.Capabilities.VMDataStores) == 0) {
		return ErrProtocol
	}
	for _, store := range s.Capabilities.VMDataStores {
		if !s.Capabilities.VMDataDisks || !store.Valid() || dataStores[store.ID] {
			return ErrProtocol
		}
		dataStores[store.ID] = true
	}
	if (s.Capabilities.VMRestoreNetworkMapping || s.Capabilities.VMRestoreOffsite) && !s.Capabilities.VMRestore {
		return ErrProtocol
	}
	if (s.Capabilities.VMRestoreReplacement && !s.Capabilities.VMRestore) ||
		(s.Capabilities.VMRestoreMountedReplace && !s.Capabilities.VMRestoreReplacement) {
		return ErrProtocol
	}
	if s.Capabilities.VMRestoreReplacementZFS && (!s.Capabilities.VMRestoreReplacement || !s.Capabilities.VMRestoreZFS) {
		return ErrProtocol
	}
	if s.Capabilities.VMRestoreZFS && (!s.Capabilities.VMRestore || !s.Capabilities.ZFS.Datasets) {
		return ErrProtocol
	}
	if len(s.Capabilities.VMRestoreDataStores) > 0 && !s.Capabilities.VMRestore {
		return ErrProtocol
	}
	seenRestoreStores := make(map[string]bool, len(s.Capabilities.VMRestoreDataStores))
	for _, datastore := range s.Capabilities.VMRestoreDataStores {
		if !datastore.Valid() || seenRestoreStores[datastore.ID] {
			return ErrProtocol
		}
		seenRestoreStores[datastore.ID] = true
	}
	if s.Capabilities.BackupDiskRestore && !s.Capabilities.VMDiskImport {
		return ErrProtocol
	}
	if s.Capabilities.BackupDiskRestoreStorage && !s.Capabilities.BackupDiskRestore {
		return ErrProtocol
	}
	if s.Capabilities.BackupDiskRestoreOffsite && !s.Capabilities.BackupDiskRestore {
		return ErrProtocol
	}
	nested := s.Capabilities.VMNestedVirtualization
	if !nested.Valid() || nested != "" && !s.Capabilities.VMEdit || nested == compute.NestedReady && !s.Capabilities.KVMDevice {
		return ErrProtocol
	}
	requiresKVM := s.Capabilities.VMNetworkHotplug || s.Capabilities.VMCPUHotplug || s.Capabilities.VMMemoryHotplug || s.Capabilities.VMDataDisks
	if (s.Capabilities.VMDataDiskTransfer || s.Capabilities.VMDataDiskRemoval) && !s.Capabilities.VMDataDiskConnection ||
		s.Capabilities.VMDataDiskConnection && !s.Capabilities.VMDataDisks ||
		s.Capabilities.VMDataDiskResize && (!s.Capabilities.VMDataDisks || !s.Capabilities.VMDiskResize) ||
		((s.Capabilities.VMMemoryBalloon || requiresKVM) &&
			(!s.Capabilities.VMEdit || !s.Capabilities.VMCreate)) ||
		(requiresKVM && !s.Capabilities.KVMDevice) {
		return ErrProtocol
	}
	seenNICs := make(map[compute.VMNICModel]bool, len(s.Capabilities.VMNICModels))
	for _, model := range s.Capabilities.VMNICModels {
		if model == "" || !model.Valid() || seenNICs[model] {
			return ErrProtocol
		}
		seenNICs[model] = true
	}
	hasLANDefault := s.Capabilities.DefaultLANVLAN == 0
	groups := make(map[uint16]bool, len(s.Capabilities.PortGroups))
	for _, group := range s.Capabilities.PortGroups {
		if !group.Valid() || groups[group.VLAN] || (s.Capabilities.PortGroupLifecycle && group.Generation == "") {
			return ErrProtocol
		}
		groups[group.VLAN] = true
		if group.VLAN == s.Capabilities.DefaultLANVLAN && group.VLAN > 1 && !group.InternetSharing && s.Capabilities.GuestLANUplink {
			hasLANDefault = true
		}
	}
	if !hasLANDefault || ((s.Capabilities.DefaultLANLinkUp || s.Capabilities.DefaultLANUntagged) && s.Capabilities.DefaultLANVLAN == 0) {
		return ErrProtocol
	}
	media := make(map[string]bool, len(s.Capabilities.ISOMedia))
	for _, file := range s.Capabilities.ISOMedia {
		if !compute.ValidMediaName(file) || media[file] {
			return ErrProtocol
		}
		media[file] = true
	}
	for _, runtime := range []Runtime{s.Capabilities.QEMU, s.Capabilities.LXC, s.Capabilities.Storage} {
		if runtime.Version != "" && !validLabel(runtime.Version, 64) {
			return ErrProtocol
		}
	}
	hasHost := false
	seen := make(map[string]struct{}, len(s.Resources))
	for _, r := range s.Resources {
		if !validLabel(r.Name, 255) || !validLabel(r.ExternalID, 300) || r.Node != s.Hostname ||
			invalidSize(r.MemoryBytes, r.TotalMemory) || invalidSize(r.DiskBytes, r.TotalDisk) ||
			(r.CPUCapacity != nil && *r.CPUCapacity <= 0) {
			return ErrProtocol
		}
		if r.MemoryPressure != nil && (r.Kind != "host" || math.IsNaN(*r.MemoryPressure) || *r.MemoryPressure < 0 || *r.MemoryPressure > 100) {
			return ErrProtocol
		}
		if r.Paused && (r.Kind != "vm" || r.Status != "suspended") {
			return ErrProtocol
		}
		if r.ConfigurationRevision != "" && (r.Kind != "vm" || !compute.ValidMediaDigest(r.ConfigurationRevision)) {
			return ErrProtocol
		}
		if !r.GuestFirmware.Valid() || !r.GuestFirmware.IsZero() && r.Kind != "vm" {
			return ErrProtocol
		}
		if r.NICModel != "" && (r.Kind != "vm" || !r.NICModel.Valid()) {
			return ErrProtocol
		}
		if r.PCIReservation != nil && (r.Kind != "vm" || !r.PCIReservation.Valid()) {
			return ErrProtocol
		}
		if !r.BootOrder.Valid() || ((r.BootOrder != "" || r.NestedVirtualization) && r.Kind != "vm") {
			return ErrProtocol
		}
		if r.SystemDiskBus != "" && (r.Kind != "vm" || (r.SystemDiskBus != compute.DiskBusVirtIO && r.SystemDiskBus != compute.DiskBusSATA)) {
			return ErrProtocol
		}
		if r.ModernCPU != nil && r.Kind != "vm" {
			return ErrProtocol
		}
		if r.MemoryBalloon != (compute.MemoryBalloon{}) || r.MemoryActualBytes != 0 {
			if r.Kind != "vm" || r.TotalMemory == nil || *r.TotalMemory <= 0 ||
				!r.MemoryBalloon.Valid(uint64(*r.TotalMemory)>>20) ||
				(r.MemoryActualBytes != 0 && (r.MemoryBalloon.MinimumMiB == 0 || r.MemoryActualBytes > uint64(*r.TotalMemory))) {
				return ErrProtocol
			}
		}
		if r.MemoryHotplug != (compute.MemoryHotplug{}) || r.InstalledMemoryMiB != 0 {
			if r.Kind != "vm" || r.TotalMemory == nil || *r.TotalMemory <= 0 ||
				!r.MemoryHotplug.Valid(uint64(*r.TotalMemory)>>20) ||
				(r.InstalledMemoryMiB != 0 && (r.MemoryHotplug.CapacityMiB == 0 || (r.Status != "running" && !r.Paused) ||
					r.InstalledMemoryMiB < r.MemoryHotplug.BaseMiB || r.InstalledMemoryMiB > uint64(*r.TotalMemory)>>20)) {
				return ErrProtocol
			}
		}
		if r.Protection != (compute.VMProtection{}) && r.Kind != "vm" {
			return ErrProtocol
		}
		if r.DataDiskController || r.Clustered || len(r.DataDisks) != 0 {
			if r.Kind != "vm" || !validDataDiskResources(r) {
				return ErrProtocol
			}
		}
		if (r.GuestPolicy != (network.GuestPolicy{}) && (r.Kind != "vm" || !r.GuestPolicy.Valid())) ||
			(r.GuestPolicyActive != nil && (r.GuestPolicy == (network.GuestPolicy{}) || r.NetworkVLAN == 0)) {
			return ErrProtocol
		}
		if r.CPUHotplugCapacity != 0 || r.CPUTopology != (compute.CPUTopology{}) || r.ActualVCPUs != 0 {
			if r.Kind != "vm" || r.CPUCapacity == nil || *r.CPUCapacity <= 0 ||
				math.Trunc(*r.CPUCapacity) != *r.CPUCapacity {
				return ErrProtocol
			}
			topologySize := *r.CPUCapacity
			if r.CPUHotplugCapacity != 0 {
				topologySize = float64(r.CPUHotplugCapacity)
			}
			if topologySize < *r.CPUCapacity ||
				(r.CPUTopology != (compute.CPUTopology{}) && float64(r.CPUTopology.Count()) != topologySize) ||
				(r.ActualVCPUs != 0 && (r.CPUHotplugCapacity == 0 || (r.Status != "running" && !r.Paused) || r.ActualVCPUs > r.CPUHotplugCapacity)) {
				return ErrProtocol
			}
		}
		if r.CPUPolicy != (compute.CPUPolicy{}) && (r.Kind != "vm" || r.CPUCapacity == nil ||
			math.Trunc(*r.CPUCapacity) != *r.CPUCapacity || r.CPUPolicy.Weight == 0 || r.CPUPolicy.Weight > compute.MaxCPUWeight ||
			float64(r.CPUPolicy.QuotaPercent) > *r.CPUCapacity*100) {
			return ErrProtocol
		}
		if r.StartPolicy != (compute.VMStartPolicy{}) && (r.Kind != "vm" || !r.StartPolicy.Valid()) {
			return ErrProtocol
		}
		if r.StoragePolicy != (compute.StoragePolicyAssignment{}) && (r.Kind != "vm" || !r.StoragePolicy.Valid()) {
			return ErrProtocol
		}
		if r.SystemDiskZFSPoolGUID != "" && (r.Kind != "vm" || !storage.ValidZFSGUID(r.SystemDiskZFSPoolGUID)) {
			return ErrProtocol
		}
		if r.QCOW2LiveEligible && (r.Kind != "vm" || r.SystemDiskZFSPoolGUID != "") {
			return ErrProtocol
		}
		if r.SystemDiskStorageID != "" && (r.Kind != "vm" || !ValidID(r.SystemDiskStorageID) || r.SystemDiskZFSPoolGUID != "" || r.Clustered) ||
			r.SystemDiskUnavailable && (r.SystemDiskStorageID == "" || r.SystemDiskBacking != nil) {
			return ErrProtocol
		}
		if r.SystemDiskBacking != nil && (r.Kind != "vm" || r.SystemDiskZFSPoolGUID != "" || !r.SystemDiskBacking.Valid()) {
			return ErrProtocol
		}
		if r.SystemDiskSnapshots != nil && (r.Kind != "vm" || r.SystemDiskUnavailable ||
			!r.SystemDiskSnapshots.Valid(r.SystemDiskZFSPoolGUID != "")) {
			return ErrProtocol
		}
		if r.StorageBacking != nil && (r.Kind != "storage" || !r.StorageBacking.Valid()) {
			return ErrProtocol
		}
		if (r.StorageFilesystem != "" && (r.Kind != "storage" || r.StorageFilesystem != "ext4" && r.StorageFilesystem != "xfs")) ||
			(r.StorageVMStoreID != "" && (r.StorageFilesystem == "" || !ValidID(r.StorageVMStoreID))) ||
			(r.StorageFreeBytes != nil && (r.StorageFilesystem == "" || r.TotalDisk == nil || invalidSize(r.StorageFreeBytes, r.TotalDisk))) {
			return ErrProtocol
		}
		if r.StorageFault != "" && (r.Kind != "vm" || r.Status != "unknown" || r.StorageFault != "io-error" && r.StorageFault != "no-space") {
			return ErrProtocol
		}
		if (r.DiskAllocatedBytes != nil && (r.Kind != "vm" || r.TotalDisk == nil || *r.DiskAllocatedBytes < 0)) ||
			(r.SystemDiskDiscard != nil && (r.Kind != "vm" || (r.Status != "running" && !r.Paused))) {
			return ErrProtocol
		}
		if r.DiskLimits != (compute.DiskLimits{}) && (r.Kind != "vm" || !s.Capabilities.VMDiskLimits || !r.DiskLimits.Valid()) {
			return ErrProtocol
		}
		if r.ContainerManaged {
			id, namespaced := strings.CutPrefix(r.ExternalID, container.InventoryPrefix)
			if r.Kind != "container" || !namespaced || !ValidID(id) {
				return ErrProtocol
			}
		} else if r.ContainerPrivileged {
			return ErrProtocol
		}
		if (r.ISO != "" && (r.Kind != "vm" || !compute.ValidMediaName(r.ISO))) ||
			(r.ISOStorageID != "" && (r.ISO == "" || !ValidID(r.ISOStorageID))) ||
			(r.ISOSHA256 != "" && (r.ISO == "" || !compute.ValidMediaDigest(r.ISOSHA256))) ||
			(r.ISOTemporary && r.ISOSHA256 == "") || (r.InstallationFinished && (r.Kind != "vm" || r.ISO != "")) ||
			(r.ISOCanPin && (r.Kind != "vm" || !r.ISOTemporary || !s.Capabilities.VMFinishInstallation)) {
			return ErrProtocol
		}
		if r.ExternalISO != (compute.ExternalISO{}) &&
			(r.Kind != "vm" || r.InstallationFinished || r.ISO != "" || r.ISOSHA256 != "" ||
				r.ISOTemporary || r.ISOCanPin || !r.ExternalISO.Valid()) {
			return ErrProtocol
		}
		if r.NetworkVLAN > network.MaxVLAN || ((r.NetworkVLAN != 0 || r.NetworkHotplug) && r.Kind != "vm") {
			return ErrProtocol
		}
		if len(r.NetworkObservedIPs) != 0 && (r.Kind != "vm" || r.Status != "running" || r.Paused ||
			r.NetworkVLAN == 0 || r.NetworkLinkUp == nil || !*r.NetworkLinkUp || !network.ValidObservedGuestIPs(r.NetworkObservedIPs)) {
			return ErrProtocol
		}
		var lastSlot uint8
		for _, adapter := range r.AdditionalNetworkAdapters {
			if r.Kind != "vm" || adapter.Slot <= lastSlot || !adapter.ValidAdditional() ||
				adapter.MTU < 0 || adapter.MTU > 65535 || !adapter.Connected() && (adapter.MTU != 0 || adapter.LinkUp != nil) ||
				adapter.MACAddress != network.MAC(network.VMPortID(r.ExternalID, adapter.Slot)) ||
				len(adapter.ObservedIPs) != 0 && (!adapter.Connected() || r.Status != "running" || r.Paused ||
					adapter.LinkUp == nil || !*adapter.LinkUp || !network.ValidObservedGuestIPs(adapter.ObservedIPs)) {
				return ErrProtocol
			}
			lastSlot = adapter.Slot
		}
		if r.NetworkGeneration != "" && (r.NetworkVLAN == 0 || !network.ValidRevision(r.NetworkGeneration)) {
			return ErrProtocol
		}
		if r.NetworkEgressKBps > network.MaxGuestEgressKBps || (r.NetworkEgressKBps != 0 && r.Kind != "vm") {
			return ErrProtocol
		}
		if r.NetworkMTU < 0 || r.NetworkMTU > 65535 || ((r.NetworkMTU != 0 || r.NetworkLinkUp != nil) && r.NetworkVLAN == 0) {
			return ErrProtocol
		}
		switch r.UbuntuInstallPhase {
		case "":
		case compute.UbuntuReady, compute.UbuntuInstalling, compute.UbuntuBooting, compute.UbuntuVerified, compute.UbuntuFailed, compute.UbuntuGuestFailed, "unknown":
			if r.Kind != "vm" {
				return ErrProtocol
			}
		default:
			return ErrProtocol
		}
		key := r.Kind + "/" + r.ExternalID
		if _, ok := seen[key]; ok {
			return ErrProtocol
		}
		seen[key] = struct{}{}
		switch r.Kind {
		case "host":
			if hasHost || r.ExternalID != s.AgentID || r.Status != "online" {
				return ErrProtocol
			}
			hasHost = true
		case "vm", "container":
			if (r.Kind == "vm" && (!s.Capabilities.QEMU.Available || !ValidID(r.ExternalID))) ||
				(r.Kind == "container" && !s.Capabilities.LXC.Available) {
				return ErrProtocol
			}
			switch r.Status {
			case "running", "stopped", "suspended", "stopping", "crashed", "unknown":
			default:
				return ErrProtocol
			}
		case "storage":
			if !s.Capabilities.Storage.Available || !ValidID(r.ExternalID) ||
				(r.Status != "available" && r.Status != "unavailable" && r.Status != "unknown") {
				return ErrProtocol
			}
		default:
			return ErrProtocol
		}
	}
	if !hasHost {
		return ErrProtocol
	}
	return nil
}

func validLabel(value string, maxLength int) bool {
	return strings.TrimSpace(value) != "" && len(value) <= maxLength && strings.IndexFunc(value, unicode.IsControl) == -1
}

func invalidSize(value, capacity *int64) bool {
	return (value != nil && *value < 0) || (capacity != nil && *capacity < 0) ||
		(value != nil && capacity != nil && *value > *capacity)
}

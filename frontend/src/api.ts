export interface Session {
  oidc?: boolean;
  setupRequired: boolean;
  installerAccount?: boolean;
  user: { id?: string; email: string; username?: string; permissions: string[] } | null;
  csrfToken?: string;
}

export interface RuntimeCapability {
  available: boolean;
  version?: string;
}

export interface QuorumMember {
  id: string;
  name?: string;
  learner: boolean;
  contactConfirmed: boolean;
}

export interface QuorumObservation {
  state: "unconfigured" | "configuration_error" | "unavailable" | "authorization_disabled" | "confirmed";
  observedAt: string;
  clusterId?: string;
  leaderId?: string;
  voters?: number;
  votesRequired?: number;
  members?: QuorumMember[];
  hostNames?: Record<string, string>;
  manageable?: boolean;
}

export interface QuorumRecoveryVM {
  vmId: string;
  name: string;
  state: "awaiting-recovery" | "awaiting-verification" | "restart-held" | "verified";
  ownerHostId?: string;
  ownerName?: string;
  canVerify: boolean;
  verifiedAt?: string;
}

export interface QuorumRecovery {
  state: "unconfigured" | "inactive" | "importing" | "administrator-required" | "recovering" | "finalizing";
  clusterId?: string;
  total: number;
  verified: number;
  staged: number;
  unlisted: number;
  vms: QuorumRecoveryVM[];
}

export type QuorumMembershipAction = "add-learner" | "promote-learner" | "remove";

export interface QuorumMembershipRequest {
  id: string;
  clusterId: string;
  kind: QuorumMembershipAction;
  peerUrl?: string;
  memberId?: string;
}

export interface QuorumMembershipJob extends JobBase {
  kind: "cluster.quorum.membership";
  request: QuorumMembershipRequest;
  result?: { clusterId: string; memberId: string };
}

export interface QuorumProvisionJob extends JobBase {
  kind: "cluster.quorum.provision";
  request: { sourceJobId: string; clusterId: string; memberId: string; nodeId: string; peerUrl: string };
  result?: { clusterId: string; memberId: string; nodeId: string; ready: boolean };
}

export interface QuorumCertificateRequests {
  request: { id: string; clusterId: string; nodeId: string; memberId: string; peerUrl: string; clientUrl: string };
  peerCsr: string;
  serverCsr: string;
  observerCsr: string;
}

export interface GuestFirmware {
  mode?: "bios" | "uefi";
  secureBoot?: boolean;
  tpm2?: boolean;
}

export interface ZFSPool {
  name: string;
  guid?: string;
  health: string;
  sizeBytes?: number;
  allocatedBytes?: number;
  freeBytes?: number;
  vmVolumeAvailableBytes?: number;
  vmVolumeCapacityBytes?: number;
  vmPlacement?: { vdevFailures: number; solidState: boolean };
  backingDisks?: string[];
}

export interface BlockBacking {
  device: string;
  disks?: string[];
}

export interface MultipathPath {
  name: string;
  number: string;
  revision?: string;
  group?: number;
  dmState: "active" | "failed" | "unknown";
  deviceState: "running" | "offline" | "unknown";
  checker: "ready" | "faulty" | "standby" | "checking" | "timeout" | "unstable" | "delayed" | "unknown";
}

export interface MultipathLUN {
  wwid: string;
  name: string;
  device: string;
  sizeBytes: number;
  suspended: boolean;
  managed: boolean;
  paths: MultipathPath[];
}

export interface MultipathInventory {
  state: "unsupported" | "unavailable" | "kernel_only" | "available";
  maps?: MultipathLUN[];
}

export interface MultipathPathChange {
  wwid: string;
  path: string;
  revision: string;
  action: "fail" | "reinstate";
}

export interface VMStorageConstraints {
  vdevFailures: number;
  media: "any" | "solid-state";
  minimumFreeGiB: number;
}

export interface VMStoragePolicy {
  id: string;
  revision: number;
  name: string;
  requirements: VMStorageConstraints & { poolGuids?: string[] };
  automaticBalancing?: boolean;
}

interface VMStorageAssignment {
  id: string;
  revision: number;
  name: string;
  constraints: VMStorageConstraints;
}

export interface ZFSDatasetInventory {
  pool: string;
  poolGuid: string;
  compressionOptions?: string[];
  datasets: {
    name: string;
    guid: string;
    type: "filesystem" | "volume" | "snapshot";
    compression?: string;
    usedBytes?: number;
    availableBytes?: number;
    referencedBytes?: number;
    volumeBytes?: number;
  }[];
}

export interface Host {
  id: string;
  name: string;
  datacenter: string;
  datacenterId: string;
  cluster: string | null;
  clusterId: string | null;
  endpoint: string;
  version: string;
  hostname: string;
  kernel: string;
  capabilities: {
    installationRole?: "all-in-one" | "compute" | "backup" | "quorum";
    hostRestartBootId?: string;
    hostConsole?: boolean;
    hostHardware?: {
      model?: string; serial?: string; uptimeSeconds?: number; cpuTemperature?: number;
      temperatures?: {name: string; label?: string; milliCelsius?: number; fault?: boolean; alarm?: boolean}[];
      fans?: { name: string; rpm?: number; alarm?: boolean; fault?: boolean }[];
      supplies?: { name:string; present?:boolean; health?:string; model?:string; serial?:string }[];
      mains?: { name: string; online: boolean; model?: string; serial?: string }[];
      power?: { name: string; label?: string; microwatts?: number; alarm?: boolean }[];
      memoryErrors?: { name: string; corrected?: number; uncorrected?: number }[];
      raid?: { name: string; level: string; state?: "optimal" | "degraded" | "offline"; degraded: number; memberFaults?: Record<string, boolean> }[];
    };
    storageLinks?: { health?:"ok"|"warning"|"error"|"unknown"; name:string; protocol:"nfs"|"smb"|"iscsi"|"fc"|"rbd"; state:"online"|"changed"|"unavailable"; capacityBytes:number; freeBytes:number }[];
    multipath?: MultipathInventory;
    kvmDevice: boolean;
    vmCreate?: boolean;
    vmCreateSATA?: boolean;
    vmModernCPU?: boolean;
    vmImportModernCPU?: boolean;
    vmDiskImport?: boolean;
    vmCloudInit?: boolean;
    vmDocker?: boolean;
    vmMountedDiskImport?: boolean;
    vmPackageImport?: boolean;
    vmXvaImport?: boolean;
    vmPower?: boolean;
    vmEdit?: boolean;
    vmDiskResize?: boolean;
    vmStorageMove?: boolean;
    vmLocalReplication?: boolean;
    vmQcow2Replication?: boolean;
    vmQcow2ReplicaPeer?: boolean;
    vmReplicaRestoreCheck?: boolean;
    vmReplicaNetworkExercise?: boolean;
    vmReplicaExerciseParticipant?: boolean;
    vmLiveQcow2Replication?: boolean;
    vmFileStorageMove?: boolean;
    vmMixedStorageMove?: boolean;
    vmStorageLiveMove?: boolean;
    vmExport?: boolean;
    vmExportImport?: boolean;
    vmImportTransfer?: boolean;
    vmDiskLimits?: boolean;
    vmDelete?: boolean;
    vmFinishInstallation?: boolean;
    isoImport?: boolean;
    isoUrl?: boolean;
    isoSha512?: boolean;
    isoPublisherSignature?: boolean;
    isoPublisherSigners?: string[];
    isoDelete?: boolean;
    isoUpload?: boolean;
    catalogVM?: boolean;
    ubuntuAutoinstall?: boolean;
    ubuntuStaticNetwork?: boolean;
    guestFirmware?: { uefi?: boolean; secureBoot?: boolean; tpm2?: boolean };
    vmGuestAgent?: boolean;
    vmObservedNetworkAddresses?: boolean;
    vmBootOrder?: boolean;
    vmProtection?: boolean;
    vmNetworkRate?: boolean;
    vmNetworkHotplug?: boolean;
    vmMultipleNetworkAdapters?: boolean;
    vmGuestPolicy?: boolean;
    vmNetworkPriority?: boolean;
    vmCpuTopology?: boolean;
    vmCpuPolicy?: boolean;
    vmStartPolicy?: boolean;
    vmStartDependencies?: boolean;
    vmNicModels?: VMNICModel[];
    vmNestedVirtualization?: VMNestedVirtualizationStatus;
    vmMemoryBalloon?: boolean;
    vmMemoryHotplug?: boolean;
    vmDataDisks?: boolean;
    vmDataDiskConnection?: boolean;
    vmDataDiskTransfer?: boolean;
    vmDataDiskResize?: boolean;
    vmDataDiskRemoval?: boolean;
    vmDataStores?: { id: string; name: string; capacityBytes: number; freeBytes: number }[];
    vmHostStorage?: { capacityBytes: number; usedBytes: number; freeBytes: number };
    localDatastoreManagement?: boolean;
    vmMountedSystemDisk?: boolean;
    recoveryDiskInventory?: boolean;
    recoveryDiskAnalysis?: boolean;
    recoveryDiskFileBrowse?: boolean;
    recoveryDiskFileDownload?: boolean;
    recoveryDiskImport?: boolean;
    vmCpuHotplug?: boolean;
    vmBackupTracking?: boolean;
    vmFilesystemSnapshots?: boolean;
    portGroups?: { vlan: number; name: string; generation?: string; internetSharing?: boolean }[];
    guestInternetIssue?: "missing_dependency" | "not_ready";
    portGroupManagement?: boolean;
    portGroupLifecycle?: boolean;
    guestUplinkManagement?: boolean;
    guestLANUplink?: boolean;
    defaultLANVlan?: number;
    defaultLANUntagged?: boolean;
    defaultLANLinkUp?: boolean;
    sharedPortGroups?: boolean;
    portMirroring?: boolean;
    vxlanManagement?: boolean;
    vxlanMonitoring?: boolean;
    isoMedia?: string[];
    isoLibrary?: boolean;
    localIsoStores?: { id: string; name: string; freeBytes: number; backing?: BlockBacking }[];
    isoShared?: boolean;
    isoPeer?: boolean;
    qemu: RuntimeCapability;
    lxc: RuntimeCapability;
    containerManagement?: boolean;
    containerTemplates?: string[];
    storage: RuntimeCapability;
    zfs?: { state: "available" | "unsupported" | "unavailable"; pools?: ZFSPool[]; datasets?: boolean; datasetChanges?: boolean; scrub?: boolean; poolCreation?: boolean; vmPolicies?: boolean };
  };
  status: string;
  lastContact: string | null;
}

export interface Resource {
  id: string;
  name: string;
  createdBy?: string;
  kind: string;
  externalId: string;
  node?: string;
  hostId: string;
  observedAt: string;
  status: string;
  stale: boolean;
  cpuCapacity?: number;
  cpuTopology?: VMCPUTopology;
  cpuPolicy?: VMCPUPolicy;
  startPolicy?: VMStartPolicy;
  memoryBytes?: number;
  totalMemory?: number;
  memoryPressure?: number;
  diskBytes?: number;
  totalDisk?: number;
  diskAllocatedBytes?: number;
  dataDisks?: { id: string; slot: number; sizeGiB: number; attached?: boolean; disconnected?: boolean; storageId?: string; backing?: BlockBacking;
    allocatedBytes?: number; snapshotDependencies?: DiskSnapshotDependencies }[];
  systemDiskBacking?: BlockBacking;
  systemDiskSnapshots?: DiskSnapshotDependencies;
  qcow2LiveEligible?: boolean;
  systemDiskStorageId?: string;
  systemDiskUnavailable?: boolean;
  storageBacking?: BlockBacking;
  storageFilesystem?: "ext4" | "xfs";
  storageVMStoreId?: string;
  storageFreeBytes?: number;
  storageFault?: "no-space" | "io-error";
  dataDiskController?: boolean;
  clustered?: boolean;
  systemDiskDiscard?: boolean;
  storagePolicy?: VMStorageAssignment;
  systemDiskZfsPoolGuid?: string;
  iso?: string;
  externalISO?: ExternalISO;
  isoSha256?: string;
  isoTemporary?: boolean;
  isoStorageId?: string;
  isoCanPin?: boolean;
  ubuntuInstallPhase?: string;
  networkVlan?: number;
  additionalNetworkAdapters?: VMAdditionalNetworkAdapter[];
  networkHotplug?: boolean;
  networkMac?: string;
  networkSwitch?: string;
  networkMtu?: number;
  networkLinkUp?: boolean;
  networkObservedIps?: string[];
  networkEgressKBps?: number;
  nicModel?: VMNICModel;
  guestPolicy?: VMGuestPolicy;
  guestPolicyActive?: boolean;
  paused?: boolean;
  configurationRevision?: string;
  memoryBalloon?: { minimumMiB: number; targetMiB?: number };
  memoryActualBytes?: number;
  memoryHotplug?: { baseMiB: number; capacityMiB: number; dimmsMiB?: number[] };
  installedMemoryMiB?: number;
  cpuHotplugCapacity?: number;
  actualVcpus?: number;
  pciReservation?: {kind:"gpu"|"vf"|"vgpu"|"none"|"unknown";device?:string;group?:number};
  nestedVirtualization?: boolean;
  modernCPU?: boolean;
  systemDiskBus?: "sata" | "virtio";
  diskLimits?: DiskLimits;
  containerManaged?: boolean;
  containerPrivileged?: boolean;
  networkGeneration?: string;
  installationFinished?: boolean;
  guestFirmware?: GuestFirmware;
  dockerHost?: boolean;
  guestAgentEnabled?: boolean;
  bootOrder?: VMBootOrder;
  protection?: VMProtection;
}

export interface PortMirrorPlan {
  id: string;
  sourceVM: string;
  sourceSlot: number;
  analyzerVM: string;
  analyzerSlot: number;
  sourcePort: string;
  analyzerPort: string;
  sourceVlan: number;
  analyzerVlan: number;
}

export type PortMirrorPreview = PortMirrorPlan & { previewToken: string };

export interface VMAdditionalNetworkAdapter {
  slot: number;
  vlan: number;
  generation?: string;
  model?: VMNICModel;
  macAddress: string;
  mtu?: number;
  linkUp?: boolean;
  egressKBps?: number;
  policy?: VMGuestPolicy;
  policyActive?: boolean;
  observedIps?: string[];
}

export interface VMGuestAgentReport {
  vmId: string;
  state: "disabled" | "inactive" | "unresponsive" | "responsive";
  addressesKnown: boolean;
  addresses?: string[];
  adapterMac?: string;
  adapterAddresses?: string[];
  additionalAdapters?: { slot: number; mac: string; addresses?: string[] }[];
  agentVersion?: string;
  osName?: string;
  kernelRelease?: string;
}

export type VMBootDevice = "disk" | "cdrom" | "network";
export type VMBootOrder = "" | `${VMBootDevice},${VMBootDevice},${VMBootDevice}`;
export type VMProtection = { delete: boolean; shutdown: boolean };
export type VMGuestRule = {
  direction: "in" | "out";
  action: "allow" | "drop";
  protocol: "any" | "tcp" | "udp";
  peer?: string;
  port?: number;
};

export type DiskSnapshotDependencies = { snapshots: number; withClones?: number; withHolds?: number; bookmarks?: number };
export type VMGuestPolicy = { allowedIPs: string[]; rules: VMGuestRule[]; priority?: "high" | "low" };
export type VMCPUTopology = { sockets: number; cores: number; threads: number };
export type VMCPUPolicy = { weight: number; quotaPercent: number };
export type VMStartPolicy = { autostart: boolean; delaySeconds: number; dependencies?: string[] };
export type VMNICModel = "virtio-net-pci" | "e1000" | "e1000e" | "rtl8139";

export interface Inventory {
  hosts: Host[];
  resources: Resource[];
}

export interface ExternalISO {
  store: string;
  path: string;
  revision: string;
}

export interface PeerISOSource {
  hostId: string;
  file: ExternalISO;
}

export interface ISOStore {
  id: string;
  name: string;
  directory: string;
  sharedId?: string;
  available: boolean;
}

export interface ISOEntry {
  name: string;
  path: string;
  directory: boolean;
  bytes?: number;
  modified?: string;
  iso?: ExternalISO;
}

export interface ISOLibrary {
  stores?: ISOStore[];
  entries?: ISOEntry[];
  next?: string;
  file?: ISOEntry;
}

export interface HiddenISOPage {
  files: { file: ExternalISO; hiddenAt: string }[];
  next?: string;
}

export interface MetricPoint {
  at: string;
  cpuPercent: number | null;
  ioWaitPercent?: number | null;
  memoryBytes: number | null;
  diskReadBytesPerSecond: number | null;
  diskWriteBytesPerSecond: number | null;
  receiveBytesPerSecond: number | null;
  sendBytesPerSecond: number | null;
  diskReadIOPS?: number | null;
  diskWriteIOPS?: number | null;
  diskReadLatencyMs?: number | null;
  diskWriteLatencyMs?: number | null;
  diskBusyPercent?: number | null;
  diskQueueDepth?: number | null;
  poolPendingIO?: number | null;
  poolActiveIO?: number | null;
}

export interface MetricHistory {
  from: string;
  to: string;
  bucketSeconds: number;
  retentionDays: number;
  lastSampleAt: string | null;
  stale: boolean;
  points: MetricPoint[];
}

export type ISOURLAuth = { kind: "basic" | "bearer"; username?: string; secret: string };

export interface ISOURLRequest {
  url: string;
  name?: string;
  sha256?: string;
  auth?: ISOURLAuth;
  storageId?: string;
}

export type VMNestedVirtualizationStatus = "ready" | "kvm_unavailable" | "cpu_unavailable" | "module_disabled";

export interface VMRequest {
  peerISO?: PeerISOSource;
  name: string;
  vcpus: number;
  memoryMiB: number;
  diskGiB: number;
  diskBus?: "sata" | "virtio";
  modernCPU?: boolean;
  zfsPoolGuid?: string;
  systemDiskStorageId?: string;
  storagePolicyId?: string;
  storagePolicyRevision?: number;
  iso?: string;
  isoStorageId?: string;
  isoUrl?: ISOURLRequest;
  externalISO?: ExternalISO;
  catalogImageId?: string;
  keepISO?: boolean;
  networkVlan?: number;
  autoinstall?: { hostname: string; username: string; timezone?: string; password?: string; sshKeys?: string[]; network?: { address: string; gateway?: string; dns: string[] } };
  networkGeneration?: string;
  guestFirmware?: GuestFirmware;
  guestAgentEnabled?: boolean;
  nestedVirtualization?: boolean;
  memoryBalloonMinimumMiB?: number;
  start: boolean;
}

export interface DiskImportSource {
  name: string;
  revision: string;
  virtualBytes: number;
  export?: { id: string; hostId?: string; artifact: { bytes: number; sha256: string } };
  recovery?: { vmId: string; zfsVolume?: { poolGuid: string; volumeGuid: string }; confirmMigrationRecord?: boolean };
  suggested?: {
    name?: string;
    vcpus?: number;
    memoryMiB?: number;
    guestFirmware?: GuestFirmware;
    sourceNetwork?: string;
    primaryNicModel?: VMNICModel;
    additionalNetworkAdapters?: { slot: number; sourceNetwork?: string; model?: VMNICModel }[];
    diskBus?: "sata" | "virtio";
    modernCPU?: boolean;
    dataDiskCount?: number;
    dataDiskGiB?: number;
    manifest?: boolean;
  };
}

export interface VMImportRequest {
  cloudInit?: { docker?: boolean; hostname: string; username: string; sshKey: string; address?: string; gateway?: string; dns?: string };
  name: string;
  vcpus: number;
  memoryMiB: number;
  diskBus: "sata" | "virtio";
  systemDiskStorageId?: string;
  modernCPU?: boolean;
  guestFirmware?: GuestFirmware;
  networkVlan?: number;
  networkGeneration?: string;
  additionalNetworks?: { slot: number; vlan: number; generation?: string }[];
  source: DiskImportSource;
}

interface JobBase {
  actorId?: string;
  id: string;
  hostId: string;
  status: string;
  errorCode?: string;
  attempts: number;
  createdAt: string;
  startedAt?: string;
  finishedAt?: string;
}

export interface HostRestartJob extends JobBase {
  kind: "host.restart";
  request: { operationId: string; bootId: string };
  phase?: "host_restart_waiting";
  result?: { state: "completed" | "failed"; newBootId?: string; code?: string };
}

export interface ISODeleteJob extends JobBase {
  kind: "iso.delete";
  request: ExternalISO;
  result?: { disposition: "removed" | "absent" };
}

export interface VMJob extends JobBase {
  kind: "vm.create";
  request: VMRequest & { storagePlacement?: { policy: VMStorageAssignment; poolGuid: string } };
  result?: { id: string; state: string };
}

export interface VMImportJob extends JobBase {
  kind: "vm.import";
  request: VMImportRequest;
  phase?: string;
  result?: { state: "completed"; vmId: string; virtualBytes: number; systemDiskStorageId?: string };
}

export interface VMExportJob extends JobBase {
  kind: "vm.export";
  request: { vmId: string; revision: string };
  phase?: "vm_export_on_host";
  result?: { bytes: number; sha256: string };
}

export type VMPowerAction = "start" | "shutdown" | "reboot" | "force-stop" | "pause" | "resume";

export interface VMPowerJob extends JobBase {
  kind: "vm.power";
  request: { vmId: string; action: VMPowerAction };
  phase?: "vm_shutdown_dispatching" | "vm_shutdown_accepted" | "vm_shutdown_requested";
  result?: VMJob["result"];
}

export interface VMEditSettings {
    revision: string; name: string; vcpus: number; memoryMiB: number; networkVlan: number; networkGeneration?: string;
    guestAgentEnabled?: boolean;
    nestedVirtualization?: boolean;
    memoryBalloonMinimumMiB?: number;
    bootOrder?: VMBootOrder;
    cpuTopology?: VMCPUTopology;
  expectedCpuHotplugCapacity?: number;
    cpuPolicy?: VMCPUPolicy;
    startPolicy?: VMStartPolicy;
    nicModel?: VMNICModel;
    protection?: VMProtection;
    networkEgressKBps?: number;
    networkAdapterSlot?: number;
    networkRateOnly?: boolean;
    networkPolicyOnly?: boolean;
    guestPolicy?: VMGuestPolicy;
    storagePolicy?: { id: string; revision?: number; placement?: { policy: VMStorageAssignment; poolGuid: string } };
}

export type VMDataDiskConnection = { diskId: string; action: "connect" | "disconnect" };
export type VMDataDiskTransfer = { sourceVmId: string; sourceRevision: string; diskId: string };
export type VMDataDiskRemoval = { diskId: string; confirmName: string };

export interface VMEditJob extends JobBase {
  kind: "vm.edit";
  request: Partial<VMEditSettings> & {
    vmId: string;
    revision: string;
    memoryTargetMiB?: number;
    dataDiskGiB?: number;
    dataDiskController?: boolean;
    dataDiskConnection?: VMDataDiskConnection;
    dataDiskTransfer?: VMDataDiskTransfer;
    dataDiskRemoval?: VMDataDiskRemoval;
  };
  result?: { id: string; revision: string };
}
export interface VMDiskResizeJob extends JobBase {
  kind: "vm.disk.resize";
  request: { vmId: string; revision: string; diskGiB: number; dataDiskId?: string };
  result?: { id: string; revision: string; diskGiB: number; dataDiskId?: string };
}
export interface VMStorageMoveJob extends JobBase {
  kind: "vm.storage.move";
  request: { vmId: string; revision: string; sourcePoolGuid?: string; destinationPoolGuid?: string;
    sourceStorageId?: string; destinationStorageId?: string; dataDiskId?: string; fileSource?: boolean;
    automaticPolicyRevision?: number; live?: boolean };
  phase?: "vm_storage_move_on_host" | "vm_storage_move_paused";
  result?: { operationId: string; source: { poolGuid: string; volumeGuid: string };
    destination: { poolGuid: string; volumeGuid: string }; sourceReleased?: boolean;
    fileMove?: { sourceStorageId?: string; destinationStorageId: string; dataDiskId?: string; live?: boolean } };
}
export interface LocalReplicationJob extends JobBase {
  kind: "vm.storage.replicate";
  phase?: "vm_replication_on_host";
  request: { vmId: string; revision: string; sourcePoolGuid?: string; destinationPoolGuid?: string;
    destinationStoreId?: string; replicaId: string; newReplica?: boolean; live?: boolean };
  result?: { operationId: string; replicaId: string; capturedAt: string; reused?: boolean } & (
    { destinationPoolGuid: string; volumeGuid: string; snapshotGuid: string; incremental: boolean; streamBytes: number } |
    { destinationStoreId: string; manifestSha256: string; fullDisks: number; incrementalDisks: number;
      chunkSourceBytes: number; chunkWrittenBytes: number; live?: boolean }
  );
}
export interface PeerReplicaReceipt {
  transferId: string;
  replicaId: string;
  storeId: string;
  pointId: string;
  manifestSha256: string;
  basePointId?: string;
  capturedAt: string;
  confirmedAt: string;
  bytesReceived: number;
  live: boolean;
  reused: boolean;
}
export interface PeerReplicationJob extends JobBase {
  kind: "vm.storage.replicate-peer";
  phase?: "vm_peer_replication_capture" | "vm_peer_replication_transfer";
  request: { vmId: string; revision: string; replicaId: string; sourceStoreId: string;
    destinationHostId: string; destinationStoreId: string; live?: boolean; newReplica?: boolean };
  result?: { sourcePoint: { capturedAt: string; manifestSha256: string }; transfer: { basePointId?: string }; receipt?: PeerReplicaReceipt };
}
export interface PeerReplicationOverview {
  jobs: PeerReplicationJob[];
  lastConfirmed?: { receipt: PeerReplicaReceipt; measuredAt: string; actualRpoSeconds?: number };
}
export interface ReplicaExerciseResult {
  state: "completed" | "failed";
  errorCode?: string;
  actualRpoSeconds?: number;
  actualRtoSeconds?: number;
  report?: {
    id: string;
    bootVerified: boolean;
    guestAgentVerified: boolean;
    integrityVerified: boolean;
    cleanupCompleted: boolean;
    applicationHealthStatus: "not-run" | "passed" | "failed";
  };
}
export interface ReplicaExercisePoint {
  id: string;
  vmId: string;
  vmName: string;
  sourceHostId: string;
  sourceHostName: string;
  sourceStoreId?: string;
  sourceDatacenterId: string;
  destinationHostId: string;
  destinationHostName: string;
  targetDatacenterId: string;
  storeName: string;
  available: boolean;
  receipt: PeerReplicaReceipt;
  lastExercise?: { id: string; status: string; errorCode?: string; result?: ReplicaExerciseResult };
}
export interface ReplicaExerciseSettings {
  timeoutSeconds: number;
  application?: string;
  arguments?: string[];
}
export interface RecoveryPlanVM extends ReplicaExerciseSettings {
  vmId: string;
  sourceHostId: string;
  sourceStoreId?: string;
  destinationHostId: string;
  destinationStoreId: string;
  dependsOn?: string[];
  exerciseNetwork?: ReplicaExerciseNetwork;
}
export interface ReplicaExerciseNetwork {
  segment: string;
  ipv4: string;
  configureIpv4?: boolean;
}
export interface RecoveryPlanConfig {
  name: string;
  primaryDatacenterId: string;
  secondaryDatacenterId: string;
  rpoSeconds: number;
  rtoSeconds: number;
  replication?: RecoveryPlanReplication;
  vms: RecoveryPlanVM[];
}
export interface RecoveryPlanReplication {
  enabled: boolean;
  intervalMinutes: number;
  allowLive?: boolean;
}
export interface RecoveryPlan {
  id: string;
  revision: string;
  config: RecoveryPlanConfig;
  updatedAt: string;
}
export interface RecoveryPlanRun {
  id: string;
  planId: string;
  planRevision: string;
  status: "running" | "completed" | "failed";
  startedAt: string;
  finishedAt?: string;
  actualRpoSeconds?: number;
  rpoTargetMet?: boolean;
  actualRtoSeconds?: number;
  rtoTargetMet?: boolean;
}
export interface RecoveryPlanRunDetail extends RecoveryPlanRun {
  config: RecoveryPlanConfig;
  networkJobId?: string;
  steps: {
    position: number;
    vmId: string;
    destinationHostId: string;
    pointId: string;
    capturedAt: string;
    status: string;
    errorCode?: string;
    jobId?: string;
    result?: ReplicaExerciseResult;
    addressVerified?: boolean;
  }[];
}
export interface ReplicaExerciseJob extends JobBase {
  kind: "vm.replica.check";
  phase?: "backup_check_on_host";
  request: ReplicaExerciseSettings & { vmId: string; pointId: string; storeId: string; manifestSha256: string };
  result?: ReplicaExerciseResult;
}
export interface ReplicaNetworkExerciseJob extends JobBase {
  kind: "vm.replica.network-check";
  phase?: "backup_check_on_host";
  request: { planRunId: string; destinationHosts?: string[];
    vms: (ReplicaExerciseNetwork & ReplicaExerciseSettings & { vmId: string; pointId: string })[] };
  result?: {
    actualRpoSeconds?: number;
    actualRtoSeconds?: number;
    cleanupCompleted: boolean;
    steps?: { vmId: string; pointId: string; state: string; errorCode?: string; addressVerified: boolean; result?: ReplicaExerciseResult }[];
  };
}
export interface PeerReplicationPlanInput {
  revision?: string;
  sourceStoreId: string;
  enabled: boolean;
  intervalMinutes: number;
  rpoMinutes: number;
  allowLive?: boolean;
}
export interface PeerReplicationPlan extends PeerReplicationPlanInput {
  id: string;
  destinationHostId: string;
  destinationStoreId: string;
  nextRunAt: string;
  availableAt: string;
  lastJobId?: string;
  lastStatus?: string;
  lastError?: string;
  lastOutcome?: string;
  lastConfirmed?: PeerReplicationOverview["lastConfirmed"];
  rpoTargetMet?: boolean;
  vmId?: string;
  recoveryPlanId?: string;
  recoveryRpoSeconds?: number;
}
export interface DiskLimits {
  readBytesPerSecond: number;
  writeBytesPerSecond: number;
  readIops: number;
  writeIops: number;
}
export interface VMDiskLimitsJob extends JobBase {
  kind: "vm.disk.limits";
  request: { vmId: string; revision: string; diskLimits: DiskLimits };
  result?: { id: string; revision: string; diskLimits: DiskLimits };
}
export interface VMDeleteJob extends JobBase {
  kind: "vm.delete";
  request: { vmId: string; revision: string; name: string; diskPolicy: "keep" | "delete" };
  result?: { id: string; disk: "retained" | "removed" | "absent"; diskPath?: string; diskDataset?: string; dataDiskCount?: number;
    diskVolume?: { poolGuid: string; volumeGuid: string }; diskStorageId?: string };
}

export type ContainerAction = "create" | "clone" | "start" | "stop" | "freeze" | "thaw" | "delete";

export interface ContainerRequest {
  action: ContainerAction;
  name?: string;
  template?: string;
  source?: string;
  privileged?: boolean;
  confirmed?: boolean;
}

export interface ContainerJob extends JobBase {
  kind: "container.change";
  request: ContainerRequest & { containerId: string; targetPrivileged: boolean };
  phase?: "container_on_host";
  result?: { id: string; state: "stopped" | "running" | "suspended" | "removed" };
}

export interface ISORequest {
  name: string;
  source: string;
  sha256?: string;
  sha512?: string;
  temporary?: boolean;
  storageId?: string;
  catalog?: { id: string; product: string; version: string; signer: string; signatureOnHost?: boolean; microsoft?: boolean };
}

export interface ISOResult {
  name: string;
  bytes: number;
  sha256: string;
  sha512?: string;
  signer?: string;
  verified: boolean;
  reused: boolean;
  policy?: "TEMPORARY" | "PERMANENT";
  storageId?: string;
}

export type ISOProgress = { bytes: number; total?: number; bytesPerSecond?: number };

export interface ISOJob extends JobBase {
  kind: "iso.download";
  request: ISORequest;
  result?: ISOResult;
  progress?: ISOProgress;
}

export interface CatalogVMJob extends JobBase {
  kind: "vm.create-with-media";
  request: Omit<VMJob["request"],"autoinstall" | "peerISO"> & { installation: ISORequest; autoinstall?: boolean; peer?: PeerISOSource };
  phase?: "downloading" | "creating" | "ubuntu_ready" | "ubuntu_installing" | "ubuntu_booting";
  installationMedia?: ISOResult;
  progress?: ISOProgress;
  result?: VMJob["result"];
}

export interface VMInstallationJob extends JobBase {
  kind: "vm.finish-installation";
  request: { vmId: string; name: string; keepISO?: boolean; media: { name?: string; sha256?: string; temporary?: boolean; storageId?: string; external?: ExternalISO } };
  result?: VMJob["result"];
}

export interface PortGroupPlan {
  name: string;
  vlan: number;
  switch: string;
  action?: "rename" | "remove";
  revision?: string;
  previousName?: string;
}

export interface PortGroupPreview extends PortGroupPlan {
  previewToken: string;
}

export interface PortGroupJob extends JobBase {
  kind: "network.portgroup.create" | "network.portgroup.rename" | "network.portgroup.remove";
  request: PortGroupPlan;
  result?: PortGroupPlan;
}

type UplinkDevice = { interface: string; mac: string; index: number; mtu: number };
type UplinkBinding = { operation: string; groups: { vlan: number; generation: string }[]; untagged?: boolean; lanDefault?: boolean };

export interface SharedManagementLANPlan {
  device: UplinkDevice;
  portGroup: { vlan: number; generation: string };
  managementDevice: string;
  method: "dhcp" | "static";
  addresses: string[];
  gateway: string;
  linkUp: boolean;
  revision: string;
}

export interface SharedManagementLANState {
  status: "idle" | "applying" | "pending" | "confirmed" | "rolled_back" | "needs_review";
  id?: string;
  plan?: SharedManagementLANPlan;
  secondsRemaining?: number;
}

export interface GuestUplink {
  device: UplinkDevice;
  linkUp: boolean;
  blocked?: string;
  binding?: UplinkBinding;
  speedMbps?: number;
  duplex?: "full" | "half";
  traffic?: { sampledAtMillis: number; receiveBytes: string; sendBytes: string };
}

export interface GuestUplinkPlan {
  device: UplinkDevice;
  before?: UplinkBinding;
  after?: UplinkBinding;
}

export interface GuestUplinkPreview extends GuestUplinkPlan {
  previewToken: string;
}

export interface GuestUplinkJob extends JobBase {
  kind: "network.uplink.change";
  request: GuestUplinkPlan;
  result?: GuestUplinkPlan;
}

export interface SharedPortGroupPlan {
  clusterId: string;
  vlan: number;
  name: string;
  hosts: { hostId: string; plan: PortGroupPlan }[];
}

export interface SharedPortGroupPreview extends SharedPortGroupPlan {
  previewToken: string;
}

export interface SharedPortGroupJob extends JobBase {
  kind: "network.portgroup.create-shared";
  request: SharedPortGroupPlan;
  result?: { generation: string; hosts: { hostId: string; confirmed: boolean; errorCode?: string }[] };
}

type VXLANBinding = { vni: number; local: string; peer: string };

export interface VXLANEndpoint {
  hostId: string;
  vlan: number;
  generation: string;
  before: VXLANBinding | null;
  after: VXLANBinding | null;
  underlay?: { interface: string; mtu: number; linkDown?: boolean };
}

export interface VXLANPair {
  name: string;
  first: VXLANEndpoint;
  second: VXLANEndpoint;
  remove?: boolean;
}

export interface VXLANPreview extends VXLANPair {
  previewToken: string;
}

export interface VXLANJob extends JobBase {
  kind: "network.vxlan.change";
  request: VXLANPair;
  result?: VXLANPair;
  phase?: "vxlan_peer" | "vxlan_rollback" | "vxlan_verify";
}

export interface VXLANHealthTarget {
  hostId: string;
  vlan: number;
}

export interface VXLANHealthEndpoint extends VXLANHealthTarget {
  observation?: {
    vlan: number;
    state: "absent" | "ready" | "port_fault" | "underlay_fault";
    binding?: VXLANBinding;
    underlay?: { interface: string; mtu: number; linkDown?: boolean };
    rxPackets?: string;
    txPackets?: string;
  };
}

export interface VXLANHealth {
  first: VXLANHealthEndpoint;
  second: VXLANHealthEndpoint;
  checkedAt: string;
  summary: "unavailable" | "absent" | "mismatch" | "degraded" | "matching";
}

export interface CatalogImage {
  id: string;
  sourceId: string;
  product: string;
  family: string;
  series: string;
  version: string;
  architecture: string;
  filename: string;
  url: string;
  sha256: string;
  sha512?: string;
  signer: string;
  signatureOnHost?: boolean;
  bytes?: number;
  lts: boolean;
  standardUntil: string;
  endOfLife?: string;
  cpuProfile?: string;
  format?: "dvd" | "disc" | "netinst" | "live" | "minimal" | "offline" | "gnome-live" | "kde-live" | "xfce-live" | "rescue" |
    "cinnamon" | "cinnamon-edge" | "mate" | "xfce" | "standard" | "extended" | "virt" | "xen";
  rolling?: boolean;
  supportPage: string;
  supportScope?: "main" | "main and community";
  unattended?: string;
  resources: { vcpus: number; memoryMiB: number; diskGiB: number };
}

export interface CatalogSnapshot {
  images: CatalogImage[];
  sources: { id: string; verifiedAt?: string; stale: boolean }[];
  windows?: WindowsOffer[];
}

export interface WindowsOffer {
  id: string;
  product: string;
  version?: string;
  downloadPage: string;
  supportPage: string;
  supportUntil?: string;
  endOfLife?: string;
  evaluation?: boolean;
  requiresTpm?: boolean;
  resources: { vcpus: number; memoryMiB: number; diskGiB: number };
  languages: { name: string; sha256?: string }[];
}

export type UpdateChannel = "stable" | "beta" | "development";

interface UpdateManifest {
  version: string;
  channel: UpdateChannel;
  artifacts: { name: string; size: number; sha256: string }[];
}

export interface UpdateRelease {
  id: string;
  tag: string;
  releaseNotes: string;
  manifest: UpdateManifest;
}

interface UpdateJobFields extends JobBase {
  request: { channel: UpdateChannel; manifestId: string };
  result?: { id: string; reused: boolean; manifest: UpdateManifest };
}

export type UpdateJob = (UpdateJobFields & { kind: "update.download" }) | (UpdateJobFields & { kind: "update.deliver" });

export interface NodeUpdatePreview {
  manifestId: string;
  planId: string;
  channel: UpdateChannel;
  installedVersion: string;
  version: string;
  add: number;
  replace: number;
  keep: number;
  reviewConfig: string[];
  prepared: boolean;
  reused: boolean;
}

interface NodeUpdateJobFields extends JobBase {
  request: { channel: UpdateChannel; manifestId: string; sourceJobId: string; expectedPlan?: string };
  result?: NodeUpdatePreview;
}

export type NodeUpdateJob = (NodeUpdateJobFields & { kind: "update.plan" }) | (NodeUpdateJobFields & { kind: "update.prepare" });

export interface BootNodeUpdate {
  planId: string;
  channel: UpdateChannel;
  version: string;
  state: "scheduled" | "rebooting" | "reboot_failed" | "installed" | "failed" | "recovery_required" | "canceled" | "not_scheduled";
  error?: string;
}

export interface BootUpdateJob extends JobBase {
  kind: "update.boot";
  request: { action: "schedule" | "cancel" | "reboot"; planId: string; revision: string; sourceJobId?: string; replaceConfig?: boolean };
  result?: BootNodeUpdate;
}

export interface HostBootUpdate {
  blockedGuests?: string[];
  guests?: {id:string;name:string}[];
  clusterId?: string;
  cluster?: string;
  restartBlocker?: "reservation" | "guests" | "health" | "observation";
  hostId: string;
  host: string;
  ready: boolean;
  canReboot: boolean;
  observedAt: string;
  boot: { revision: string; update: BootNodeUpdate | null };
}

export interface NodeUpdateInstallation {
  hostId: string;
  host: string;
  planId: string;
  manifestId: string;
  channel: UpdateChannel;
  previousVersion: string;
  version: string;
  kernel: string;
  observedAt: string;
}

export interface UpdateState {
  source?: string;
  installedVersion: string;
  ready: boolean;
  distributionReady: boolean;
  issue?: string;
  downloads: UpdateJob[];
  distributions: UpdateJob[];
  plans: NodeUpdateJob[];
  installations?: NodeUpdateInstallation[];
  rollouts?: {moves?:{vm:string;name?:string;reason?:"profile"|"layout"|"";from:string;to:string;phase:string;live:boolean}[];evacuate?:boolean; id:string; clusterId:string; index:number; state:string; reason:string; steps:{mode?:"maintenance"|"migrate";vm?:string;target?:string;automatic?:boolean;hostId:string;version:string}[]}[];
  bootHosts?: HostBootUpdate[];
  bootJobs?: BootUpdateJob[];
}

export interface NodeHostKey {
  address: string;
  port: number;
  ip: string;
  fingerprint: string;
  algorithm: string;
}

export interface NodePreflightSummary {
  id: string;
  address: string;
  hostname: string;
  inspectedAt: string;
  status: "compatible" | "review_required" | "unsupported";
}

export interface NodePreflightDisk {
  name: string;
  type: string;
  size: number;
  fstype?: string;
  model?: string;
  ro: boolean;
  rm: boolean;
  mountpoints?: (string | null)[];
  children?: NodePreflightDisk[];
}

export interface NodePreflightReport extends NodePreflightSummary, NodeHostKey {
  os: { id: string; version: string; name: string; kernel: string };
  cpu: { architecture: string; model: string; logical: number; virtualization?: string; kvmDevice: boolean };
  memoryBytes: number;
  rootFreeBytes: number;
  varFreeBytes: number;
  disks: NodePreflightDisk[];
  interfaces: { name: string; state: string; addresses: string[] }[];
  services: string[];
  virtualizationProcesses: string[];
  configuredVms: number;
  configuredContainers: number;
  findings: string[];
  missing?: string[];
  proposal: { name: string; roles: string[]; managementInterface?: string; storageCandidates?: string[] };
  stages?: NodeBootstrapStage[];
  dependencies?: NodeDependencyInstallation[];
  enrollment?: NodeBootstrapEnrollment;
  pendingEnrollment?: NodeBootstrapPending;
}

export interface NodeBootstrapStage {
  manifestId: string;
  version: string;
  channel: UpdateChannel;
  confirmedAt: string;
  reused: boolean;
}

export interface NodeBootstrapEnrollment {
  hostId: string;
  manifestId: string;
  name: string;
  datacenter: string;
  cluster: string;
  endpoint: string;
  version: string;
  enrolledAt: string;
}

export interface NodeBootstrapPending {
  pending: true;
  manifestId: string;
  endpoint: string;
  version: string;
  name: string;
  datacenter: string;
  cluster: string;
  kernel: string;
  lastKernel?: string;
  requestedAt: string;
  scheduledAt?: string;
}

export interface NodeDependencyProfile {
  manifestId: string;
  packages: string[];
  bytes: number;
}

export interface NodeDependencyInstallation {
  manifestId: string;
  packages: string[];
  installedAt: string;
  cacheReused: boolean;
  resumed: boolean;
  kernel?: { running: string; installed: string; rebootRequired: boolean };
}

export type BackupVerificationRequest = { repositoryId: string; pointId: string; manifestSha256: string; offsite?: boolean };

export interface BackupVerificationJob extends JobBase {
  kind: "backup.verify";
  phase?: "backup_verify_on_host";
  request: BackupVerificationRequest;
  result?: BackupVerificationRequest & { files: number; verifiedAt: string; protectedUntil?: string;
    vm?: { name: string; additionalNetworkAdapters?: { slot: number; vlan: number }[] };
    disks?: { systemBytes: number; dataDisks?: { id: string; slot: number; sizeGiB: number }[]; dataDiskMetadataInvalid?: boolean } };
}

export type RetentionPolicy = {
  vmId?: string;
  keepLast?: number;
  keepHourly?: number;
  keepDaily?: number;
  keepWeekly?: number;
  keepMonthly?: number;
  keepYearly?: number;
};

export type RetentionPolicyInput = {
  revision?: string; enabled: boolean; cron: string; policy: RetentionPolicy; reclaimBlocks: boolean;
};

export type ScheduledRetentionPolicy = RetentionPolicyInput & {
  id: string; revision: string; nextRunAt: string; lastOutcome?: string; lastRunStatus?: string;
  lastError?: string; lastExpiryJobId?: string; lastReclaimJobId?: string;
};

export type RetentionProtection = { manualHold: boolean; protected: boolean };
export type RetentionPoint = RetentionProtection & {
  id: string; vmId: string; manifestSha256: string; createdAt: string; keep: boolean;
};
export type RetentionPreviewPage = {
  planId: string; asOf: string; pointCount: number; expireCount: number; nextOffset?: number; points: RetentionPoint[];
};

export type RetentionSubmission =
  { operation: "apply"; run: { planId: string; asOf: string; policy: RetentionPolicy } } |
  { operation: "protect"; change: { pointId: string; manifestSha256: string; previous: RetentionProtection; protection: RetentionProtection } } |
  { operation: "collect" };

export interface BackupRetentionJob extends JobBase {
  kind: "backup.retention";
  phase?: "backup_retention_on_host";
  request: RetentionSubmission & { repositoryId: string };
  result?: {
    operation: RetentionSubmission["operation"]; expiredCount: number; keptCount: number;
    protection?: RetentionProtection; collection?: { removedChunks: number; removedStoredBytes: number };
  };
}

export type BackupMode = "full" | "incremental";

export type VMBackupTrackingReport = {
  vmId: string;
  state: "unsupported" | "unavailable" | "unconfigured" | "tracking" | "needs_full" | "partial";
  resetRevision?: string;
  configurationRevision?: string;
  dataDisks?: { diskId: string; state: "unconfigured" | "tracking" | "needs_full" | "partial" | "full_copy" | "unavailable"; resetRevision?: string }[];
};

export interface BackupCreationJob extends JobBase {
  kind: "backup.create";
  phase?: "backup_create_on_host";
  request: { repositoryId: string; vmId: string; revision: string };
  result?: { pointId: string; manifestSha256: string; storedBytes: number; virtualBytes: number; mode?: BackupMode; basePointId?: string };
}

export interface FilesystemSnapshotJob extends JobBase {
  kind: "vm.filesystem.snapshot";
  phase?: "filesystem_snapshot_on_host";
  request: { vmId: string; planId: string; revision: string; keep: number };
  result?: { operationId: string; snapshot: string };
}

export interface FilesystemSnapshotRestoreJob extends JobBase {
  kind: "vm.filesystem.restore";
  phase?: "filesystem_restore_on_host";
  progress?: { stage: "prepare" | "stage" | "copy" | "verify" | "publish"; percent?: number };
  request: { sourceVmId: string; sourceRevision: string; generationId: string; vmId: string; name: string; replaceOperationId?: string };
  result?: { vmId: string; virtualBytes: number };
}

export interface BackupRestoreJob extends JobBase {
  kind: "backup.restore";
  phase?: "backup_restore_on_host";
  request: BackupVerificationRequest & { name?: string; networkVlan?: number; networkGeneration?: string; zfsPoolGuid?: string;
    dataStorageId?: string; replaceVmId?: string; replaceRevision?: string; confirmName?: string;
    additionalNetworks?: { slot: number; vlan: number; generation?: string }[] };
  result?: { vmId: string; vmName: string; restoredAt: string; virtualBytes: number; networkVlan?: number; zfsPoolGuid?: string; dataStorageId?: string };
}

export interface BackupDiskRestoreJob extends JobBase {
  kind: "backup.restore-disk";
  phase?: "backup_restore_on_host";
  request: BackupVerificationRequest & { diskId?: string; storageId?: string };
  result?: { diskName: string; restoredAt: string; virtualBytes: number; storageName?: string; directory?: string };
}

export interface BackupFilePreparationJob extends JobBase {
  kind: "backup.prepare-files";
  phase?: "backup_file_prepare_on_host";
  request: BackupVerificationRequest;
  result?: BackupVerificationRequest & {
    id: string; preparedAt: string; expiresAt: string;
    disks: { systemBytes: number; dataDisks?: { id: string; slot: number; sizeGiB: number }[]; dataDiskMetadataInvalid?: boolean };
  };
}

export interface BackupCheckJob extends JobBase {
  kind: "backup.check";
  phase?: "backup_check_on_host";
  request: BackupVerificationRequest & { timeoutSeconds: number; application?: string; arguments?: string[] };
  result?: {
    id: string;
    backupCompleted: boolean;
    integrityVerified: boolean;
    bootVerified: boolean;
    guestAgentVerified: boolean;
    restoreTested: boolean;
    cleanupCompleted: boolean;
    applicationHealthStatus: "not-run" | "passed" | "failed";
  };
}

export interface BackupCopyJob extends JobBase {
  kind: "backup.copy";
  phase?: "backup_copy_on_host";
  request: BackupVerificationRequest & { destinationRepositoryId: string };
  result?: { storedBytes: number; copiedAt: string; files: number; reused?: boolean; protectedUntil?: string };
}

export type ZFSChange = { poolGuid: string; datasetGuid: string; dataset: string } & (
  { action: "compression"; compression: string; previousCompression: string } |
  { action: "snapshot"; snapshot: string }
);

export interface ZFSChangeJob extends JobBase {
  kind: "storage.zfs.dataset.change";
  request: ZFSChange;
  result?: { datasetGuid: string; compression?: string; snapshot?: string; snapshotGuid?: string };
}

export interface ZFSScrubStatus {
  poolGuid: string;
  pool: string;
  state: "idle" | "running" | "paused" | "completed" | "canceled" | "busy";
  startedAt?: string;
  finishedAt?: string;
  repairSize?: string;
  scanErrors?: number;
  dataErrors?: number;
  progress?: number;
  etaSeconds?: number;
  canStart: boolean;
}

export interface ZFSScrubJob extends JobBase {
  kind: "storage.zfs.scrub";
  phase?: "zfs_scrub_on_host";
  request: { poolGuid: string };
  result?: ZFSScrubStatus;
}

export type ZFSPoolLayout = "single" | "mirror" | "raidz1" | "raidz2" | "raidz3";

export interface ZFSPoolDiskRef {
  id: string;
  revision: string;
}

export interface ZFSPoolDisk extends ZFSPoolDiskRef {
  device: string;
  byId?: string;
  model?: string;
  serial?: string;
  sizeBytes: number;
  blocked?: "unstable" | "nonlocal" | "readonly" | "removable" | "too_small" | "in_use" | "signature" | "unavailable" | "identity_conflict";
}

export interface ZFSPoolCreatePlan {
  name: string;
  layout: ZFSPoolLayout;
  disks: ZFSPoolDiskRef[];
}

export interface ZFSPoolCreateJob extends JobBase {
  kind: "storage.zfs.pool.create";
  request: ZFSPoolCreatePlan;
  result?: { pool: string; poolGuid: string; layout: ZFSPoolLayout; memberCount: number };
}

export interface MultipathPathJob extends JobBase {
  kind: "storage.multipath.path";
  request: MultipathPathChange;
  result?: MultipathPathChange & { dmState: "active" | "failed" };
}

export interface LocalDatastoreJob extends JobBase {
  kind: "storage.local.change";
  request: { name: string; disk?: ZFSPoolDiskRef; importId?: string; detachId?: string; format?: "ext4" | "xfs"; replaceId?: string; replaceType?: string };
  result?: { name: string; filesystem?: { uuid: string; byId?: string; type?: "ext4" | "xfs" }; detached?: boolean };
}

export type Job = VMJob | VMImportJob | VMExportJob | CatalogVMJob | ISOJob | ISODeleteJob | VMInstallationJob | VMPowerJob | VMEditJob | VMDiskResizeJob | VMStorageMoveJob | LocalReplicationJob | PeerReplicationJob | ReplicaExerciseJob | ReplicaNetworkExerciseJob | VMDiskLimitsJob | VMDeleteJob | ContainerJob | PortGroupJob | SharedPortGroupJob | GuestUplinkJob | VXLANJob | UpdateJob | NodeUpdateJob | BootUpdateJob | HostRestartJob | QuorumMembershipJob | QuorumProvisionJob | BackupVerificationJob | BackupRetentionJob | BackupCreationJob | FilesystemSnapshotJob | FilesystemSnapshotRestoreJob | BackupRestoreJob | BackupDiskRestoreJob | BackupFilePreparationJob | BackupCheckJob | BackupCopyJob | ZFSChangeJob | ZFSScrubJob | ZFSPoolCreateJob | MultipathPathJob | LocalDatastoreJob;
export type JobDetail = Job & { events: { status: string; detail?: string; at: string }[] };

export interface RecoveryDisk {
  vmId: string;
  diskId?: string;
  name: string;
  format: "qcow2" | "zvol";
  sizeBytes?: number;
  revision?: string;
  review?: boolean;
  retired?: boolean;
  zfsVolume?: { poolGuid: string; volumeGuid: string };
  zfsReadOnly?: boolean;
}

export interface RecoveryDiskAnalysis {
  header: "standalone" | "invalid" | "requires-backing" | "encrypted" | "external-data" | "unsupported-features";
  check: "not-run" | "consistent" | "corrupted" | "leaked-clusters" | "unavailable";
  version?: number;
  virtualBytes?: number;
  backingName?: string;
  dirty?: boolean;
  corrupt?: boolean;
  corruptions?: number;
  leaks?: number;
  partitions?: RecoveryPartitionTable;
}

export type RecoveryDiskFileEntry = { name: string; nameBase64?: string };
export type RecoveryDiskFilePage = {
  action: "filesystems" | "directory" | "entry";
  filesystems?: {device: string; type: string}[];
  entries?: RecoveryDiskFileEntry[];
  nextOffset?: number;
  kind?: "directory" | "file" | "other";
};
export type RecoveryDiskDownload = { id: string; name: string; bytes: number; sha256: string; expiresAt: string };

export interface RecoveryPartitionTable {
  scheme: "gpt" | "mbr" | "unknown";
  state: "readable" | "primary-only" | "backup-only" | "damaged" | "conflict" | "not-found" | "unavailable";
  sectorBytes?: number;
  partitions?: { number: number; startSector: string; sectors: string; type: string; name?: string }[];
}

export interface RecoveryDiskInventory {
  disks: RecoveryDisk[];
  zfsState: "available" | "unavailable" | "unsupported";
}

export class RequestError extends Error {
  constructor(public readonly status: number, public readonly code: string) {
    super(code);
  }
}

export async function api<T>(path: string, method = "GET", data?: object, csrf?: string,
  options?: RequestOptions): Promise<T> {
  const response = await request(path, method, data, csrf, options);
  if (response.status === 204) return undefined as T;
  return response.json();
}

export async function downloadHostSupportBundle(hostID: string, csrf: string): Promise<Blob> {
  const response = await request("/hosts/" + encodeURIComponent(hostID) + "/support-bundle", "POST", undefined,
    csrf, undefined, "application/zip");
  if (response.headers.get("Content-Type") !== "application/zip") throw new RequestError(502, "request_failed");
  return response.blob();
}

type RequestOptions = { signal?: AbortSignal; headers?: HeadersInit };

export async function request(path: string, method: string, data?: object, csrf?: string, options?: RequestOptions,
  accept = "application/json"): Promise<Response> {
  const headers = new Headers(options?.headers);
  const binary = data instanceof Blob;
  headers.set("Accept", accept);
  if (data && !headers.has("Content-Type")) headers.set("Content-Type", binary ? "application/octet-stream" : "application/json");
  if (csrf) headers.set("X-CSRF-Token", csrf);
  const response = await fetch("/api/v1" + path, {
    method,
    credentials: "same-origin",
    cache: "no-store",
    headers,
    body: binary ? data : data ? JSON.stringify(data) : undefined,
    signal: options?.signal,
  });
  if (!response.ok) {
    const body = await response.json().catch(() => null);
    throw new RequestError(response.status, body?.code ?? "request_failed");
  }
  return response;
}

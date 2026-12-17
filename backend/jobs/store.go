package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/media"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/backup-engine"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/container-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
	"virtualization-platform/update-engine"
)

var (
	ErrInvalid  = errors.New("invalid request")
	ErrNotFound = errors.New("job or host not found")
	ErrConflict = errors.New("job identifier already used")
)

// The existing progress column holds either a media transfer or a snapshot stage.
type JobProgress struct {
	*media.Progress
	*compute.SnapshotRestoreProgress
}

type Job struct {
	ID                   string          `json:"id"`
	OrganizationID       string          `json:"-"`
	ActorID              string          `json:"actorId"`
	HostID               string          `json:"hostId"`
	Kind                 string          `json:"kind"`
	Request              json.RawMessage `json:"request"`
	Status               string          `json:"status"`
	Result               json.RawMessage `json:"result,omitempty"`
	Progress             *JobProgress    `json:"progress,omitempty"`
	Phase                string          `json:"phase,omitempty"`
	InstallationMedia    *media.Result   `json:"installationMedia,omitempty"`
	InstallationDeadline *time.Time      `json:"-"`
	ContainerAttempt     int             `json:"-"`
	ErrorCode            string          `json:"errorCode,omitempty"`
	Attempts             int             `json:"attempts"`
	CreatedAt            time.Time       `json:"createdAt"`
	StartedAt            *time.Time      `json:"startedAt,omitempty"`
	FinishedAt           *time.Time      `json:"finishedAt,omitempty"`
}

type Event struct {
	Status string    `json:"status"`
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at"`
}

type Detail struct {
	Job
	Events []Event `json:"events"`
}

type Service struct {
	restoreBackup        func(context.Context, string, string, string, backup.RestoreRequest) (backup.RestoreStatus, error)
	restoreBackupDisk    func(context.Context, string, string, string, backup.DiskRestoreRequest) (backup.DiskRestoreStatus, error)
	prepareBackupFiles   func(context.Context, string, string, string, backup.VerificationRequest) (backup.FilePreparationStatus, error)
	checkBackup          func(context.Context, string, string, string, backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error)
	checkReplicaRestore  func(context.Context, string, string, string, backup.ReplicaRestoreCheckRequest) (backup.ReplicaRestoreCheckStatus, error)
	checkReplicaNetwork  func(context.Context, string, string, string, backup.ReplicaNetworkExerciseRequest) (backup.ReplicaNetworkExerciseStatus, error)
	exerciseParticipant  exerciseParticipantDial
	copyBackup           func(context.Context, string, string, string, backup.CopyRequest) (backup.CopyStatus, error)
	createBackup         func(context.Context, string, string, string, backup.CreationRequest) (backup.CreationStatus, error)
	filesystemSnapshot   func(context.Context, string, string, string, compute.FilesystemSnapshotRequest) (compute.FilesystemSnapshotStatus, error)
	snapshotRestore      func(context.Context, string, string, compute.FilesystemSnapshotRestoreRequest) (compute.FilesystemSnapshotRestoreStatus, error)
	snapshotCatalog      func(context.Context, string, string, compute.FilesystemSnapshotCatalogQuery) (compute.FilesystemSnapshotCatalog, error)
	verifyBackup         func(context.Context, string, string, string, backup.VerificationRequest) (backup.VerificationStatus, error)
	retainBackups        func(context.Context, string, string, string, backup.RetentionRequest) (backup.RetentionStatus, error)
	copyPeerISO          PeerISOCopy
	deleteISO            DeleteISOOperation
	db                   *pgxpool.Pool
	vault                *secrets.Vault
	createVM             func(context.Context, string, string, string, agent.VMRequest) (agent.VMResult, error)
	importVM             func(context.Context, string, string, string, compute.VMImportSpec) (compute.VMImportStatus, error)
	exportVM             func(context.Context, string, string, string, compute.VMExportSpec) (compute.VMExportStatus, error)
	moveVMStorage        func(context.Context, string, string, string, compute.StorageMoveSpec) (compute.StorageMoveStatus, error)
	replicateLocalDisk   func(context.Context, string, string, string, compute.LocalReplicationSpec) (compute.LocalReplicationStatus, error)
	copyReplicaPoint     func(context.Context, string, string, string, string, agent.ReplicaPeerCopy) (agent.ReplicaPeerReceipt, error)
	downloadISO          func(context.Context, string, string, string, media.Request, func(media.Progress) error) (media.Result, error)
	finishInstallation   func(context.Context, string, string, string, agent.FinishInstallationInput) (agent.VMResult, error)
	cleanupISO           func(context.Context, pgx.Tx, string, string, string, media.CacheReference) (media.CacheDisposition, error)
	verifyUbuntu         func(context.Context, string, string, string) (agent.UbuntuResult, error)
	applyPortGroup       func(context.Context, string, string, string, agent.PortGroupPlan) (agent.PortGroupPlan, error)
	applyGuestUplink     func(context.Context, string, string, string, network.UplinkPlan) (network.UplinkPlan, error)
	applyVXLAN           func(context.Context, string, string, string, network.VXLANPlan) error
	inspectVXLAN         func(context.Context, string, string, string, uint16) (network.VXLANObservation, error)
	powerVM              func(context.Context, string, string, string, agent.PowerInput, func(agent.ShutdownProgress)) (agent.VMResult, error)
	editVM               func(context.Context, string, string, string, agent.VMEditInput) (agent.VMEditResult, error)
	resizeVMDisk         func(context.Context, string, string, string, agent.DiskResizeInput) (agent.DiskResizeResult, error)
	setVMDiskLimits      func(context.Context, string, string, string, agent.DiskLimitsInput) (agent.DiskLimitsResult, error)
	changeZFSDataset     func(context.Context, string, string, string, storage.ZFSChange) (storage.ZFSChangeResult, error)
	changeMultipath      func(context.Context, string, string, string, storage.MultipathPathChange) (storage.MultipathPathResult, error)
	scrubZFS             func(context.Context, string, string, string, string) (agent.ZFSScrubRun, error)
	createZFSPool        func(context.Context, string, string, string, storage.ZFSPoolCreatePlan) (storage.ZFSPoolCreated, error)
	changeLocalDatastore func(context.Context, string, string, string, storage.LocalDatastoreChange) (agent.LocalDatastoreResult, error)
	deleteVM             func(context.Context, string, string, string, agent.VMDeleteInput) (agent.VMDeleteResult, error)
	containerJob         func(context.Context, string, string, string, container.JobInput) (container.JobStatus, error)
	downloadUpdate       func(context.Context, string, string) (*update.StagedUpdate, error)
	deliverUpdate        func(context.Context, string, string, string, string) (update.StagedUpdate, error)
	planUpdate           func(context.Context, string, string, string, agent.UpdatePlanRequest) (update.NodePreview, error)
	controlRolloutMove   func(context.Context, string, string, compute.RolloutMove) (compute.RolloutMove, error)
	controlBootUpdate    func(context.Context, string, string, update.BootNodeCommand) (update.BootNodeUpdate, error)
	controlHostRestart   func(context.Context, string, string, update.HostRestartCommand) (update.HostRestartReceipt, error)
	quorumMembership     func(context.Context, string, string, agent.QuorumMembershipCommand) (agent.QuorumMembershipResult, error)
	quorumProvision      func(context.Context, string, string, cluster.QuorumProvisionRequest) (cluster.QuorumProvisionResult, error)
}

type NativeWorkerOperations struct {
	RestoreBackup          func(context.Context, string, string, string, backup.RestoreRequest) (backup.RestoreStatus, error)
	RestoreBackupDisk      func(context.Context, string, string, string, backup.DiskRestoreRequest) (backup.DiskRestoreStatus, error)
	PrepareBackupFiles     func(context.Context, string, string, string, backup.VerificationRequest) (backup.FilePreparationStatus, error)
	CheckBackup            func(context.Context, string, string, string, backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error)
	CheckReplicaRestore    func(context.Context, string, string, string, backup.ReplicaRestoreCheckRequest) (backup.ReplicaRestoreCheckStatus, error)
	CheckReplicaNetwork    func(context.Context, string, string, string, backup.ReplicaNetworkExerciseRequest) (backup.ReplicaNetworkExerciseStatus, error)
	OpenReplicaParticipant exerciseParticipantDial
	CopyBackup             func(context.Context, string, string, string, backup.CopyRequest) (backup.CopyStatus, error)
	CreateBackup           func(context.Context, string, string, string, backup.CreationRequest) (backup.CreationStatus, error)
	FilesystemSnapshot     func(context.Context, string, string, string, compute.FilesystemSnapshotRequest) (compute.FilesystemSnapshotStatus, error)
	SnapshotRestore        func(context.Context, string, string, compute.FilesystemSnapshotRestoreRequest) (compute.FilesystemSnapshotRestoreStatus, error)
	SnapshotCatalog        func(context.Context, string, string, compute.FilesystemSnapshotCatalogQuery) (compute.FilesystemSnapshotCatalog, error)
	VerifyBackup           func(context.Context, string, string, string, backup.VerificationRequest) (backup.VerificationStatus, error)
	RetainBackups          func(context.Context, string, string, string, backup.RetentionRequest) (backup.RetentionStatus, error)
	ImportVM               func(context.Context, string, string, string, compute.VMImportSpec) (compute.VMImportStatus, error)
	ExportVM               func(context.Context, string, string, string, compute.VMExportSpec) (compute.VMExportStatus, error)
	MoveVMStorage          func(context.Context, string, string, string, compute.StorageMoveSpec) (compute.StorageMoveStatus, error)
	ReplicateLocalDisk     func(context.Context, string, string, string, compute.LocalReplicationSpec) (compute.LocalReplicationStatus, error)
	CopyReplicaPoint       func(context.Context, string, string, string, string, agent.ReplicaPeerCopy) (agent.ReplicaPeerReceipt, error)
	CopyPeerISO            PeerISOCopy
	DeleteISO              DeleteISOOperation
	ApplyGuestUplink       func(context.Context, string, string, string, network.UplinkPlan) (network.UplinkPlan, error)
	VXLAN                  VXLANWorkerOperations
	PowerVM                func(context.Context, string, string, string, agent.PowerInput, func(agent.ShutdownProgress)) (agent.VMResult, error)
	EditVM                 func(context.Context, string, string, string, agent.VMEditInput) (agent.VMEditResult, error)
	ResizeVMDisk           func(context.Context, string, string, string, agent.DiskResizeInput) (agent.DiskResizeResult, error)
	SetVMDiskLimits        func(context.Context, string, string, string, agent.DiskLimitsInput) (agent.DiskLimitsResult, error)
	ChangeZFSDataset       func(context.Context, string, string, string, storage.ZFSChange) (storage.ZFSChangeResult, error)
	ChangeMultipath        func(context.Context, string, string, string, storage.MultipathPathChange) (storage.MultipathPathResult, error)
	ScrubZFS               func(context.Context, string, string, string, string) (agent.ZFSScrubRun, error)
	CreateZFSPool          func(context.Context, string, string, string, storage.ZFSPoolCreatePlan) (storage.ZFSPoolCreated, error)
	ChangeLocalDatastore   func(context.Context, string, string, string, storage.LocalDatastoreChange) (agent.LocalDatastoreResult, error)
	DeleteVM               func(context.Context, string, string, string, agent.VMDeleteInput) (agent.VMDeleteResult, error)
	ContainerJob           func(context.Context, string, string, string, container.JobInput) (container.JobStatus, error)
	DownloadUpdate         func(context.Context, string, string) (*update.StagedUpdate, error)
	DeliverUpdate          func(context.Context, string, string, string, string) (update.StagedUpdate, error)
	PlanUpdate             func(context.Context, string, string, string, agent.UpdatePlanRequest) (update.NodePreview, error)
	ControlRolloutMove     func(context.Context, string, string, compute.RolloutMove) (compute.RolloutMove, error)
	ControlBootUpdate      func(context.Context, string, string, update.BootNodeCommand) (update.BootNodeUpdate, error)
	ControlHostRestart     func(context.Context, string, string, update.HostRestartCommand) (update.HostRestartReceipt, error)
	QuorumMembership       func(context.Context, string, string, agent.QuorumMembershipCommand) (agent.QuorumMembershipResult, error)
	QuorumProvision        func(context.Context, string, string, cluster.QuorumProvisionRequest) (cluster.QuorumProvisionResult, error)
}

func New(db *pgxpool.Pool, vault *secrets.Vault,
	createVM func(context.Context, string, string, string, agent.VMRequest) (agent.VMResult, error),
	downloadISO func(context.Context, string, string, string, media.Request, func(media.Progress) error) (media.Result, error),
	finishInstallation func(context.Context, string, string, string, agent.FinishInstallationInput) (agent.VMResult, error),
	cleanupISO func(context.Context, pgx.Tx, string, string, string, media.CacheReference) (media.CacheDisposition, error),
	verifyUbuntu func(context.Context, string, string, string) (agent.UbuntuResult, error),
	applyPortGroup func(context.Context, string, string, string, agent.PortGroupPlan) (agent.PortGroupPlan, error),
	native ...NativeWorkerOperations,
) *Service {
	s := &Service{db: db, vault: vault, createVM: createVM, downloadISO: downloadISO,
		finishInstallation: finishInstallation, cleanupISO: cleanupISO, verifyUbuntu: verifyUbuntu, applyPortGroup: applyPortGroup}
	if len(native) > 0 {
		s.restoreBackup = native[0].RestoreBackup
		s.restoreBackupDisk = native[0].RestoreBackupDisk
		s.prepareBackupFiles = native[0].PrepareBackupFiles
		s.checkBackup = native[0].CheckBackup
		s.checkReplicaRestore = native[0].CheckReplicaRestore
		s.checkReplicaNetwork = native[0].CheckReplicaNetwork
		s.exerciseParticipant = native[0].OpenReplicaParticipant
		s.copyBackup = native[0].CopyBackup
		s.createBackup = native[0].CreateBackup
		s.filesystemSnapshot = native[0].FilesystemSnapshot
		s.snapshotRestore = native[0].SnapshotRestore
		s.snapshotCatalog = native[0].SnapshotCatalog
		s.verifyBackup = native[0].VerifyBackup
		s.retainBackups = native[0].RetainBackups
		s.importVM = native[0].ImportVM
		s.exportVM = native[0].ExportVM
		s.moveVMStorage = native[0].MoveVMStorage
		s.replicateLocalDisk = native[0].ReplicateLocalDisk
		s.copyReplicaPoint = native[0].CopyReplicaPoint
		s.applyGuestUplink = native[0].ApplyGuestUplink
		s.applyVXLAN, s.inspectVXLAN = native[0].VXLAN.Apply, native[0].VXLAN.Inspect
		s.powerVM = native[0].PowerVM
		s.editVM = native[0].EditVM
		s.resizeVMDisk = native[0].ResizeVMDisk
		s.setVMDiskLimits = native[0].SetVMDiskLimits
		s.changeZFSDataset = native[0].ChangeZFSDataset
		s.changeMultipath = native[0].ChangeMultipath
		s.scrubZFS = native[0].ScrubZFS
		s.createZFSPool = native[0].CreateZFSPool
		s.changeLocalDatastore = native[0].ChangeLocalDatastore
		s.deleteVM = native[0].DeleteVM
		s.containerJob = native[0].ContainerJob
		s.downloadUpdate = native[0].DownloadUpdate
		s.deliverUpdate = native[0].DeliverUpdate
		s.planUpdate = native[0].PlanUpdate
		s.controlRolloutMove = native[0].ControlRolloutMove
		s.controlBootUpdate = native[0].ControlBootUpdate
		s.controlHostRestart = native[0].ControlHostRestart
		s.quorumMembership = native[0].QuorumMembership
		s.quorumProvision = native[0].QuorumProvision
		s.copyPeerISO = native[0].CopyPeerISO
		s.deleteISO = native[0].DeleteISO
	}
	return s
}

const (
	CreateVM           = "vm.create"
	CreateVMWithMedia  = "vm.create-with-media"
	DownloadISO        = "iso.download"
	FinishInstallation = "vm.finish-installation"
	CreatePortGroup    = "network.portgroup.create"
	RenamePortGroup    = "network.portgroup.rename"
	RemovePortGroup    = "network.portgroup.remove"
)

const columns = `id::text,organization_id::text,actor_id::text,COALESCE(host_id::text,''),kind,request,status,result,progress,error_code,
	attempts,created_at,started_at,finished_at,phase,installation_media,installation_deadline,container_attempt`

func (j *Job) destinations() []any {
	return []any{&j.ID, &j.OrganizationID, &j.ActorID, &j.HostID, &j.Kind, &j.Request, &j.Status, &j.Result, &j.Progress,
		&j.ErrorCode, &j.Attempts, &j.CreatedAt, &j.StartedAt, &j.FinishedAt, &j.Phase, &j.InstallationMedia, &j.InstallationDeadline, &j.ContainerAttempt}
}

func (s *Service) SubmitVM(ctx context.Context, actor auth.User, hostID, id string, request agent.VMRequest) (Job, error) {
	var job Job
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		return submitVMInTx(ctx, tx, actor, hostID, id, request, &job)
	})
	return job, err
}

func submitVMInTx(ctx context.Context, tx pgx.Tx, actor auth.User, hostID, id string, request agent.VMRequest, job *Job) error {
	request.Name = strings.TrimSpace(request.Name)
	if !agent.ValidID(hostID) || request.ISOSHA256 != "" || request.ISOTemporary || request.ISOCacheID != "" ||
		request.UbuntuProfile != nil || request.StoragePlacement != nil || !request.Valid(id) {
		return ErrInvalid
	}
	if err := requireHost(ctx, tx, actor.OrganizationID, hostID); err != nil {
		return err
	}
	if request.ISO != "" || request.ExternalISO.Valid() {
		if err := LockMediaSubmissions(ctx, tx, hostID); err != nil {
			return err
		}
	}
	if err := bindVMPortGroup(ctx, tx, hostID, id, CreateVM, &request); err != nil {
		return err
	}
	if err := bindVMStoragePolicy(ctx, tx, actor, hostID, id, CreateVM, &request); err != nil {
		return err
	}
	var created bool
	var err error
	*job, created, err = enqueue(ctx, tx, actor, hostID, id, CreateVM, request)
	if err != nil || !created {
		return err
	}
	if err := requireVMPlacement(ctx, tx, hostID, request); err != nil {
		return err
	}
	if err := requireISOStore(ctx, tx, hostID, request.ISOStorageID); err != nil {
		return err
	}
	return CheckExternalISOVisible(ctx, tx, actor.OrganizationID, hostID, request.ExternalISO)
}

func requireVMPlacement(ctx context.Context, tx pgx.Tx, host string, request agent.VMRequest) error {
	if request.DiskBus == compute.DiskBusSATA || request.ModernCPU {
		var sata, modernCPU bool
		if err := tx.QueryRow(ctx, `SELECT capabilities @> '{"vmCreateSATA":true}'::jsonb,
			capabilities @> '{"vmModernCPU":true}'::jsonb FROM host_connections WHERE id=$1`, host).Scan(&sata, &modernCPU); err != nil {
			return err
		}
		if request.DiskBus == compute.DiskBusSATA && !sata {
			return agent.VMError{Code: "vm_sata_unavailable"}
		}
		if request.ModernCPU && !modernCPU {
			return agent.VMError{Code: "vm_modern_cpu_unavailable"}
		}
	}
	if err := requireGuestFirmware(ctx, tx, host, request.GuestFirmware); err != nil {
		return err
	}
	if request.GuestAgentEnabled {
		if err := requireVMGuestAgent(ctx, tx, host); err != nil {
			return err
		}
	}
	if request.NestedVirtualization {
		if err := requireVMNestedVirtualization(ctx, tx, host, true); err != nil {
			return err
		}
	}
	if request.MemoryBalloonMinimumMiB != 0 {
		if err := requireVMMemoryBalloon(ctx, tx, host); err != nil {
			return err
		}
	}
	if request.SystemDiskStorageID != "" {
		var offered bool
		err := tx.QueryRow(ctx, `SELECT status='reachable' AND capabilities @>
			jsonb_build_object('vmCreate', true, 'vmMountedSystemDisk', true, 'vmDataStores', jsonb_build_array(jsonb_build_object('id', $2::text)))
			FROM host_connections WHERE id=$1`, host, request.SystemDiskStorageID).Scan(&offered)
		if err != nil {
			return err
		}
		if !offered {
			return agent.VMError{Code: "vm_system_datastore_unavailable"}
		}
	}
	if request.ZFSPoolGUID == "" || request.StoragePlacement != nil {
		return nil
	}
	var available *string
	err := tx.QueryRow(ctx, `SELECT pool->>'vmVolumeAvailableBytes'
		FROM host_connections, jsonb_array_elements(COALESCE(capabilities#>'{zfs,pools}', '[]'::jsonb)) pool
		WHERE id=$1 AND status='reachable' AND capabilities @> '{"vmCreate":true,"zfs":{"state":"available"}}'::jsonb
		AND pool->>'guid'=$2 AND pool->>'health'='ONLINE'`, host, request.ZFSPoolGUID).Scan(&available)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && available == nil) {
		return agent.VMError{Code: "vm_zfs_pool_unavailable"}
	}
	if err != nil {
		return err
	}
	bytes, err := strconv.ParseUint(*available, 10, 64)
	if err != nil {
		return agent.VMError{Code: "vm_zfs_pool_unavailable"}
	}
	if bytes < request.DiskGiB<<30 {
		return agent.VMError{Code: "vm_disk_capacity"}
	}
	return nil
}

func requireVMMemoryBalloon(ctx context.Context, tx pgx.Tx, host string) error {
	var supported bool
	if err := tx.QueryRow(ctx, `SELECT capabilities @> '{"vmMemoryBalloon":true}'::jsonb
		FROM host_connections WHERE id=$1`, host).Scan(&supported); err != nil {
		return err
	}
	if !supported {
		return agent.VMError{Code: "vm_memory_balloon_unavailable"}
	}
	return nil
}

func requireVMNestedVirtualization(ctx context.Context, tx pgx.Tx, host string, enabled bool) error {
	var status compute.NestedVirtualizationStatus
	if err := tx.QueryRow(ctx, `SELECT COALESCE(capabilities->>'vmNestedVirtualization', '')
		FROM host_connections WHERE id=$1`, host).Scan(&status); err != nil {
		return err
	}
	if (enabled || status == "") && status != compute.NestedReady {
		return agent.VMError{Code: status.ErrorCode()}
	}
	return nil
}

func requireVMGuestAgent(ctx context.Context, tx pgx.Tx, host string) error {
	var supported bool
	if err := tx.QueryRow(ctx, `SELECT capabilities @> '{"vmGuestAgent":true}'::jsonb
		FROM host_connections WHERE id=$1`, host).Scan(&supported); err != nil {
		return err
	}
	if !supported {
		return agent.VMError{Code: "vm_guest_agent_unsupported"}
	}
	return nil
}

func requireGuestFirmware(ctx context.Context, tx pgx.Tx, host string, firmware compute.GuestFirmware) error {
	if !firmware.NeedsHostSupport() {
		return nil
	}
	var available compute.GuestFirmwareSupport
	if err := tx.QueryRow(ctx, `SELECT COALESCE(capabilities->'guestFirmware', '{}'::jsonb)
		FROM host_connections WHERE id=$1`, host).Scan(&available); err != nil {
		return err
	}
	if !available.Supports(firmware) {
		return agent.VMError{Code: "vm_firmware_unavailable"}
	}
	return nil
}

func requireHost(ctx context.Context, tx pgx.Tx, org, host string) error {
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM host_connections
		WHERE id=$1 AND organization_id=$2)`, host, org).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	return nil
}

func bindVMPortGroup(ctx context.Context, tx pgx.Tx, host, id, kind string, request *agent.VMRequest) error {
	if request.NetworkVLAN == 0 {
		return nil
	}
	var saved string
	err := tx.QueryRow(ctx, `SELECT COALESCE(request->>'networkGeneration','')
		FROM jobs WHERE id=$1 AND host_id=$2 AND kind=$3`, id, host, kind).Scan(&saved)
	if err == nil {
		if request.NetworkGeneration == "" {
			request.NetworkGeneration = saved
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var available bool
	var current *string
	err = tx.QueryRow(ctx, `SELECT COALESCE(jsonb_array_length(capabilities->'portGroups'),0) > 0,
		(SELECT COALESCE(port_group->>'generation','')
		 FROM jsonb_array_elements(capabilities->'portGroups') AS groups(port_group)
		 WHERE port_group->>'vlan'=$2 LIMIT 1)
		FROM host_connections WHERE id=$1`, host, strconv.Itoa(int(request.NetworkVLAN))).Scan(&available, &current)
	if err != nil {
		return err
	}
	if !available {
		return agent.VMError{Code: "vm_network_unavailable"}
	}
	if current == nil {
		return agent.VMError{Code: "vm_network_missing"}
	}
	if request.NetworkGeneration != "" && request.NetworkGeneration != *current {
		return agent.VMError{Code: "port_group_plan_changed"}
	}
	request.NetworkGeneration = *current
	return nil
}

func enqueue(ctx context.Context, tx pgx.Tx, actor auth.User, hostID, id, kind string, payload any) (Job, bool, error) {
	var job Job
	if hostID != "" && (strings.HasPrefix(kind, "vm.") || strings.HasPrefix(kind, "backup.") || kind == ChangeContainer) {
		if kind == CreateVM || kind == CreateVMWithMedia || kind == PowerVM || kind == "backup.restore" {
			if _, err := tx.Exec(ctx, `UPDATE cluster_policy SET standby=NULL,next_move=now()+make_interval(secs=>cooldown_seconds),decision='{"reason":"wake_demand"}' WHERE standby=$1 AND cluster_id IN (SELECT id FROM host_clusters WHERE organization_id=$2)`, hostID, actor.OrganizationID); err != nil {
				return Job{}, false, err
			}
		}
		power, ok := payload.(PowerRequest)
		shutdown := ok && kind == PowerVM && (power.Action == compute.PowerShutdown || power.Action == compute.PowerForceStop)
		if err := checkRolloutAdmission(ctx, tx, actor.OrganizationID, hostID, id); err != nil {
			if shutdown && errors.Is(err, ErrConflict) {
				var safe bool
				e := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM cluster_rollouts r WHERE r.organization_id=$1 AND r.state='paused' AND r.reason IN ('no_target','guests') AND r.steps->0->>'mode'='maintenance' AND r.steps->0->>'hostId'=$2 AND NOT EXISTS(SELECT FROM cluster_rollout_moves m WHERE m.rollout=r.id AND m.phase<>'confirmed'))`, actor.OrganizationID, hostID).Scan(&safe)
				if e != nil {
					return Job{}, false, e
				}
				if safe {
					err = nil
				}
			}
			if err != nil {
				return Job{}, false, err
			}
		}
	}
	result, err := tx.Exec(ctx, `INSERT INTO jobs (id,organization_id,actor_id,host_id,kind,request)
		VALUES ($1,$2,$3,NULLIF($4,'')::uuid,$5,$6) ON CONFLICT (id) DO NOTHING`, id, actor.OrganizationID, actor.ID, hostID, kind, payload)
	if err != nil {
		return Job{}, false, err
	}
	var same bool
	err = tx.QueryRow(ctx, `SELECT `+columns+`,request=$4::jsonb FROM jobs WHERE id=$1 AND organization_id=$2 AND kind=$3`,
		id, actor.OrganizationID, kind, payload).Scan(append(job.destinations(), &same)...)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (job.ActorID != actor.ID || job.HostID != hostID || !same)) {
		return Job{}, false, ErrConflict
	}
	if err != nil || result.RowsAffected() == 0 {
		return job, false, err
	}
	if err := event(ctx, tx, id, "queued", ""); err != nil {
		return Job{}, false, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
		VALUES ($1,$2,$3,$4,'queued')`, actor.OrganizationID, actor.ID, id, kind)
	return job, true, err
}

func (s *Service) List(ctx context.Context, organizationID string) ([]Job, error) {
	return s.list(ctx, organizationID)
}

type HistoryPage struct {
	Jobs []Job  `json:"jobs"`
	Next string `json:"next"`
}

func (s *Service) History(ctx context.Context, org, before, status string) (HistoryPage, error) {
	const limit = 30
	switch status {
	case "", "active", "queued", "running", "retrying", "completed", "failed", "recovery_required", "canceled":
	default:
		return HistoryPage{}, ErrInvalid
	}
	var cursor *string
	if before != "" {
		if !agent.ValidID(before) {
			return HistoryPage{}, ErrInvalid
		}
		cursor = &before
	}
	// Match jobs_org_created_idx: older timestamps first after the cursor,
	// breaking timestamp ties by increasing ID. Status may change between polls.
	rows, err := s.db.Query(ctx, `WITH anchor AS (
		SELECT created_at AS stamp,id AS boundary FROM jobs WHERE organization_id=$1 AND id=$2
	)
	SELECT `+columns+` FROM jobs LEFT JOIN anchor ON true
	WHERE organization_id=$1 AND ($3::text='' OR status=$3 OR ($3='active' AND status IN ('queued','retrying','running')))
	AND ($2::uuid IS NULL OR created_at<stamp OR (created_at=stamp AND id>boundary))
	ORDER BY created_at DESC,id LIMIT $4`, org, cursor, status, limit+1)
	if err != nil {
		return HistoryPage{}, err
	}
	items, err := collectJobs(rows)
	if err != nil {
		return HistoryPage{}, err
	}
	page := HistoryPage{Jobs: items}
	if len(items) > limit {
		page.Jobs, page.Next = items[:limit], items[limit-1].ID
	}
	return page, nil
}

// A worker returns a dispatched operation to the queue between host polls.
// Keep "running" backward compatible and expose the full outstanding count.
type JobCounts struct {
	Running int64 `json:"running"`
	Active  int64 `json:"active"`
}

func (s *Service) Counts(ctx context.Context, organizationID string) (JobCounts, error) {
	var count JobCounts
	err := s.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='running'), count(*) FROM jobs
        WHERE organization_id=$1 AND status IN ('running','queued','retrying')`, organizationID).Scan(&count.Running, &count.Active)
	return count, err
}

func (s *Service) list(ctx context.Context, organizationID string, kinds ...string) ([]Job, error) {
	rows, err := s.db.Query(ctx, `SELECT `+columns+` FROM jobs
		WHERE organization_id=$1 AND ($2::text[] IS NULL OR kind=ANY($2)) ORDER BY created_at DESC,id LIMIT 30`, organizationID, kinds)
	if err != nil {
		return nil, err
	}
	return collectJobs(rows)
}

func collectJobs(rows pgx.Rows) ([]Job, error) {
	return pgx.AppendRows(make([]Job, 0), rows, func(row pgx.CollectableRow) (Job, error) {
		var job Job
		err := row.Scan(job.destinations()...)
		return job, err
	})
}

func (s *Service) Get(ctx context.Context, organizationID, id string) (Detail, error) {
	if !agent.ValidID(id) {
		return Detail{}, ErrNotFound
	}
	var detail Detail
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT `+columns+` FROM jobs
			WHERE id=$1 AND organization_id=$2`, id, organizationID).Scan(detail.destinations()...); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		rows, err := tx.Query(ctx, `SELECT status,detail,occurred_at FROM job_events WHERE job_id=$1 ORDER BY sequence`, id)
		if err != nil {
			return err
		}
		detail.Events, err = pgx.AppendRows(make([]Event, 0), rows, func(row pgx.CollectableRow) (Event, error) {
			var entry Event
			err := row.Scan(&entry.Status, &entry.Detail, &entry.At)
			return entry, err
		})
		return err
	})
	return detail, err
}

func event(ctx context.Context, tx pgx.Tx, id, status, detail string) error {
	_, err := tx.Exec(ctx, "INSERT INTO job_events (job_id,status,detail) VALUES ($1,$2,$3)", id, status, detail)
	return err
}

package agent

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"virtualization-platform/backend/media"
	"virtualization-platform/backup-engine"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/container-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

func ServerTLS(authority []byte) (*tls.Config, error) {
	trust := x509.NewCertPool()
	if !trust.AppendCertsFromPEM(authority) {
		return nil, errors.New("agent requires its controller trust certificate")
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs:  trust,
	}, nil
}

type NativeOperations struct {
	LocalPairing             func(context.Context, string, LocalPairingInput) (LocalPairingState, error)
	ManagementGateway        ManagementGatewayControl
	SSHAccess                func(context.Context, string, SSHAccessCommand) (SSHAccessState, error)
	QuorumObservation        func(context.Context, string) cluster.QuorumObservation
	QuorumMembership         func(context.Context, string, cluster.MembershipRequest, bool) (cluster.MembershipReceipt, error)
	QuorumProvision          func(context.Context, string, cluster.QuorumProvisionRequest) (cluster.QuorumProvisionResult, error)
	QuorumCertificates       func(context.Context, string, cluster.QuorumKeyRequest) (cluster.QuorumCertificateRequests, error)
	HAFailovers              func(context.Context, string, cluster.HAEventCursor) (*cluster.HAEventPage, error)
	HostRestart              HostRestartControl
	HostConsole              HostConsoleDial
	ConsolePreview           func(context.Context, string) ([]byte, error)
	RestoreBackup            func(context.Context, string, backup.RestoreRequest) (backup.RestoreStatus, error)
	RestoreBackupDisk        func(context.Context, string, backup.DiskRestoreRequest) (backup.DiskRestoreStatus, error)
	PrepareBackupFiles       func(context.Context, string, backup.VerificationRequest) (backup.FilePreparationStatus, error)
	CheckBackup              func(context.Context, string, backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error)
	CheckReplicaRestore      func(context.Context, string, backup.ReplicaRestoreCheckRequest) (backup.ReplicaRestoreCheckStatus, error)
	CheckReplicaNetwork      func(context.Context, string, backup.ReplicaNetworkExerciseRequest) (backup.ReplicaNetworkExerciseStatus, error)
	ReplicaExerciseStream    func(context.Context, string) (net.Conn, error)
	CopyBackup               func(context.Context, string, backup.CopyRequest) (backup.CopyStatus, error)
	ReplicateLocalDisk       func(context.Context, string, compute.LocalReplicationSpec) (compute.LocalReplicationStatus, error)
	CreateBackup             func(context.Context, string, backup.CreationRequest) (backup.CreationStatus, error)
	FilesystemSnapshot       func(context.Context, string, compute.FilesystemSnapshotRequest) (compute.FilesystemSnapshotStatus, error)
	SnapshotRestore          func(context.Context, string, compute.FilesystemSnapshotRestoreRequest) (compute.FilesystemSnapshotRestoreStatus, error)
	SnapshotCatalog          func(context.Context, string, compute.FilesystemSnapshotCatalogQuery) (compute.FilesystemSnapshotCatalog, error)
	VerifyBackup             func(context.Context, string, backup.VerificationRequest) (backup.VerificationStatus, error)
	PreviewBackupRetention   func(context.Context, string, backup.RetentionPreviewQuery) (backup.RetentionPreviewPage, error)
	RunBackupRetention       func(context.Context, string, backup.RetentionRequest) (backup.RetentionStatus, error)
	BackupCatalog            func(context.Context, string, backup.CatalogQuery) (backup.Catalog, error)
	TestS3Connection         func(context.Context, string, backup.S3ConnectionRequest) (backup.S3RepositoryCheck, error)
	RegisterS3Repository     func(context.Context, string, backup.S3RegistrationRequest) (backup.S3RepositoryCheck, error)
	TestSFTPConnection       func(context.Context, string, backup.SFTPConnectionRequest) (backup.SFTPRepositoryCheck, error)
	RegisterSFTPRepository   func(context.Context, string, backup.SFTPRegistrationRequest) (backup.SFTPRepositoryCheck, error)
	TestWebDAVConnection     func(context.Context, string, backup.WebDAVConnectionRequest) (backup.WebDAVRepositoryCheck, error)
	RegisterWebDAVRepository func(context.Context, string, backup.WebDAVRegistrationRequest) (backup.WebDAVRepositoryCheck, error)
	NativeBackupNode         func(context.Context, string, backup.NativeBackupNodeCommand) (backup.NativeBackupNodeState, error)
	TestFTPSConnection       func(context.Context, string, backup.FTPSConnectionRequest) (backup.FTPSRepositoryCheck, error)
	RegisterFTPSRepository   func(context.Context, string, backup.FTPSRegistrationRequest) (backup.FTPSRepositoryCheck, error)
	TestRsyncConnection      func(context.Context, string, backup.RsyncConnectionRequest) (backup.RsyncRepositoryCheck, error)
	RegisterRsyncRepository  func(context.Context, string, backup.RsyncRegistrationRequest) (backup.RsyncRepositoryCheck, error)
	TestNFSConnection        func(context.Context, string, backup.NFSConnectionRequest) (backup.MountedRepositoryCheck, error)
	RegisterNFSRepository    func(context.Context, string, backup.NFSRegistrationRequest) (backup.MountedRepositoryCheck, error)
	TestSMBConnection        func(context.Context, string, backup.SMBConnectionRequest) (backup.MountedRepositoryCheck, error)
	RegisterSMBRepository    func(context.Context, string, backup.SMBRegistrationRequest) (backup.MountedRepositoryCheck, error)
	ListLocalBackupStorage   func(context.Context, string, struct{}) ([]backup.LocalBackupStorage, error)
	TestLocalRepository      func(context.Context, string, backup.LocalRepositoryRequest) (backup.LocalRepositoryCheck, error)
	RegisterLocalRepository  func(context.Context, string, backup.LocalRepositoryRegistration) (backup.LocalRepositoryCheck, error)
	PreviewDiskImport        func(context.Context, string, DiskImportQuery) (compute.DiskImportSource, error)
	ImportVM                 func(context.Context, string, compute.VMImportSpec) (compute.VMImportStatus, error)
	ExportVM                 func(context.Context, string, compute.VMExportSpec) (compute.VMExportStatus, error)
	OpenVMExport             func(string) (*os.File, compute.VMExportArtifact, error)
	MoveVMStorage            func(context.Context, string, compute.StorageMoveSpec) (compute.StorageMoveStatus, error)
	PowerVM                  func(context.Context, string, PowerInput) (VMResult, error)
	ShutdownProgress         func(context.Context, string, PowerInput) (ShutdownProgress, error)
	EditVM                   func(context.Context, string, VMEditInput) (VMEditResult, error)
	Docker                   func(context.Context, string, compute.DockerRequest) (compute.DockerResult, error)
	VMGuestAgent             func(context.Context, string, struct{}) (compute.GuestAgentReport, error)
	VMBackupTracking         func(context.Context, string, struct{}) (compute.BackupTrackingReport, error)
	ResetVMBackupTracking    func(context.Context, string, compute.BackupTrackingReset) (compute.BackupTrackingReport, error)
	ResizeVMDisk             func(context.Context, string, DiskResizeInput) (DiskResizeResult, error)
	SetVMDiskLimits          func(context.Context, string, DiskLimitsInput) (DiskLimitsResult, error)
	DeleteVM                 func(context.Context, string, VMDeleteInput) (VMDeleteResult, error)
	BrowseISO                func(context.Context, string, compute.ISOLibraryRequest) (compute.ISOLibraryResult, error)
	VerifyISOShare           func(context.Context, string, compute.ISOShareRequest) (compute.ISOShareResult, error)
	ISOPeer                  *ISOPeer
	ContainerJob             func(context.Context, string, container.JobInput) (container.JobStatus, error)
	VXLAN                    VXLANOperations
	Uplinks                  UplinkOperations
	SharedLAN                SharedLANOperations
	PortMirrors              PortMirrorOperations
	ReadRecoveryDisks        func(context.Context, string, struct{}) (compute.RecoveryDiskInventory, error)
	InspectRecoveryDisk      func(context.Context, string, compute.RecoveryDiskAnalysisRequest) (compute.RecoveryDiskAnalysis, error)
	BrowseRecoveryDisk       func(context.Context, string, compute.RecoveryDiskFileQuery) (compute.RecoveryDiskFilePage, error)
	BackupMount              func(context.Context, string, compute.BackupMountOperation) (compute.BackupMountStatus, error)
	PrepareRecoveryDownload  func(context.Context, string, compute.RecoveryDownloadRequest) (compute.RecoveryDownload, error)
	OpenRecoveryDownload     func(string) (*os.File, compute.RecoveryDownload, error)
	QuorumRecovery           func(context.Context, string, struct{}) (cluster.RecoveryObservation, error)
	VerifyQuorumRecovery     func(context.Context, string, RecoveryVerificationRequest) (RecoveryVerificationReceipt, error)
	ReadZFSDatasets          func(context.Context, string, ZFSPoolQuery) (storage.ZFSDatasetInventory, error)
	ChangeMultipathPath      func(context.Context, string, storage.MultipathPathChange) (storage.MultipathPathResult, error)
	ChangeZFSDataset         func(context.Context, string, storage.ZFSChange) (storage.ZFSChangeResult, error)
	ReadZFSScrub             func(context.Context, string, ZFSPoolQuery) (storage.ZFSScrubStatus, error)
	ScrubZFS                 func(context.Context, string, ZFSPoolQuery) (ZFSScrubRun, error)
	ReadZFSPoolCandidates    func(context.Context, string, struct{}) (storage.ZFSPoolCandidates, error)
	CreateZFSPool            func(context.Context, string, storage.ZFSPoolCreatePlan) (storage.ZFSPoolCreated, error)
	ListLocalDatastores      func(context.Context, string, struct{}) (storage.LocalDatastoreInventory, error)
	ChangeLocalDatastore     func(context.Context, string, storage.LocalDatastoreChange) (LocalDatastoreResult, error)
	UpdateReceiver           *UpdateReceiver
}

func Handler(token, agentID string, inventory func(context.Context) (Snapshot, error),
	createVM func(context.Context, string, VMRequest) (VMResult, error), importer *media.Downloader,
	finishInstallation func(context.Context, string, FinishInstallationInput) (VMResult, error),
	verifyUbuntu func(context.Context, string, UbuntuVerification) (UbuntuResult, error),
	planPortGroup func(context.Context, string, PortGroupChange) (PortGroupPlan, error),
	applyPortGroup func(context.Context, string, PortGroupPlan) (PortGroupPlan, error),
	openConsole func(context.Context, string, ConsoleKind) (net.Conn, error),
	native ...NativeOperations,
) (http.Handler, error) {
	if !ValidToken(token) {
		return nil, errors.New("agent requires a 32-byte base64url token")
	}
	tokenDigest := sha256.Sum256([]byte(token))
	var operations NativeOperations
	if len(native) > 0 {
		operations = native[0]
	}
	mux := http.NewServeMux()
	if operations.LocalPairing != nil {
		mux.HandleFunc("PUT /v1/local-pairing/{id}", boundedOperationHandler(agentID, make(chan struct{}, 1), "node_join_input", operations.LocalPairing,
			func(id string, input LocalPairingInput) bool { return id == agentID && input.Valid() }, 55*time.Second, 2048))
	}
	if operations.ManagementGateway != nil {
		mux.HandleFunc("PUT /v1/management-gateway/{id}", managementGatewayHandler(agentID, operations.ManagementGateway))
	}
	if operations.RestoreBackup != nil {
		mux.HandleFunc("PUT /v1/backup-restores/{id}", backupRestoreHandler(agentID, operations.RestoreBackup))
	}
	if operations.RestoreBackupDisk != nil {
		mux.HandleFunc("PUT /v1/backup-disk-restores/{id}", backupDiskRestoreHandler(agentID, operations.RestoreBackupDisk))
	}
	if operations.PrepareBackupFiles != nil {
		mux.HandleFunc("PUT /v1/backup-file-preparations/{id}", backupFilePreparationHandler(agentID, operations.PrepareBackupFiles))
	}
	if operations.CheckBackup != nil {
		mux.HandleFunc("PUT /v1/backup-checks/{id}", backupCheckHandler(agentID, operations.CheckBackup))
	}
	if operations.CheckReplicaRestore != nil {
		mux.HandleFunc("PUT /v1/replica-restore-checks/{id}", replicaRestoreCheckHandler(agentID, operations.CheckReplicaRestore))
	}
	if operations.CheckReplicaNetwork != nil {
		mux.HandleFunc("PUT /v1/replica-network-exercises/{id}", replicaNetworkExerciseHandler(agentID, operations.CheckReplicaNetwork))
	}
	if operations.ReplicaExerciseStream != nil {
		mux.HandleFunc("GET "+replicaExerciseParticipantPath+"{id}",
			replicaExerciseParticipantHandler(agentID, operations.ReplicaExerciseStream))
	}
	if operations.CopyBackup != nil {
		mux.HandleFunc("PUT /v1/backup-copies/{id}", backupCopyHandler(agentID, operations.CopyBackup))
	}
	if operations.ReplicateLocalDisk != nil {
		mux.HandleFunc("PUT /v1/local-replications/{id}", localReplicationHandler(agentID, operations.ReplicateLocalDisk))
	}
	if operations.CreateBackup != nil {
		mux.HandleFunc("PUT /v1/backup-creations/{id}", backupCreationHandler(agentID, operations.CreateBackup))
	}
	if operations.FilesystemSnapshot != nil {
		mux.HandleFunc("PUT /v1/filesystem-snapshot-jobs/{id}", filesystemSnapshotHandler(agentID, operations.FilesystemSnapshot))
	}
	if operations.SnapshotRestore != nil {
		mux.HandleFunc("PUT /v1/filesystem-snapshot-restores/{id}", filesystemSnapshotRestoreHandler(agentID, operations.SnapshotRestore))
	}
	if operations.SnapshotCatalog != nil {
		mux.HandleFunc("PUT /v1/filesystem-snapshot-catalog/{id}", filesystemSnapshotCatalogHandler(agentID, operations.SnapshotCatalog))
	}
	if operations.VerifyBackup != nil {
		mux.HandleFunc("PUT /v1/backup-verifications/{id}", backupVerificationHandler(agentID, operations.VerifyBackup))
	}
	if operations.PreviewBackupRetention != nil {
		mux.HandleFunc("PUT /v1/backup-retention-preview/{id}", backupRetentionPreviewHandler(agentID, operations.PreviewBackupRetention))
	}
	if operations.RunBackupRetention != nil {
		mux.HandleFunc("PUT /v1/backup-retention/{id}", backupRetentionHandler(agentID, operations.RunBackupRetention))
	}
	if operations.BackupCatalog != nil {
		mux.HandleFunc("PUT /v1/backup-catalog/{id}", backupCatalogHandler(agentID, operations.BackupCatalog))
	}
	if operations.TestS3Connection != nil {
		mux.HandleFunc("PUT /v1/backup-repository-s3-test/{id}", backupS3TestHandler(agentID, operations.TestS3Connection))
	}
	if operations.RegisterS3Repository != nil {
		mux.HandleFunc("PUT /v1/backup-repository-s3-register/{id}", backupS3RegistrationHandler(agentID, operations.RegisterS3Repository))
	}
	if operations.TestSFTPConnection != nil {
		mux.HandleFunc("PUT /v1/backup-repository-sftp-test/{id}", backupSFTPTestHandler(agentID, operations.TestSFTPConnection))
	}
	if operations.RegisterSFTPRepository != nil {
		mux.HandleFunc("PUT /v1/backup-repository-sftp-register/{id}", backupSFTPRegistrationHandler(agentID, operations.RegisterSFTPRepository))
	}
	if operations.TestNFSConnection != nil {
		mux.HandleFunc("PUT /v1/backup-repository-nfs-test/{id}", backupNFSTestHandler(agentID, operations.TestNFSConnection))
	}
	if operations.RegisterNFSRepository != nil {
		mux.HandleFunc("PUT /v1/backup-repository-nfs-register/{id}", backupNFSRegistrationHandler(agentID, operations.RegisterNFSRepository))
	}
	if operations.TestSMBConnection != nil {
		mux.HandleFunc("PUT /v1/backup-repository-smb-test/{id}", backupSMBTestHandler(agentID, operations.TestSMBConnection))
	}
	if operations.RegisterSMBRepository != nil {
		mux.HandleFunc("PUT /v1/backup-repository-smb-register/{id}", backupSMBRegistrationHandler(agentID, operations.RegisterSMBRepository))
	}
	if operations.ListLocalBackupStorage != nil {
		mux.HandleFunc("PUT /v1/backup-repository-local-storage/{id}", localBackupStorageHandler(agentID, operations.ListLocalBackupStorage))
	}
	if operations.TestLocalRepository != nil {
		mux.HandleFunc("PUT /v1/backup-repository-local-test/{id}", localBackupTestHandler(agentID, operations.TestLocalRepository))
	}
	if operations.RegisterLocalRepository != nil {
		mux.HandleFunc("PUT /v1/backup-repository-local-register/{id}", localBackupRegistrationHandler(agentID, operations.RegisterLocalRepository))
	}
	if operations.TestWebDAVConnection != nil {
		mux.HandleFunc("PUT /v1/backup-repository-webdav-test/{id}", backupWebDAVTestHandler(agentID, operations.TestWebDAVConnection))
	}
	if operations.RegisterWebDAVRepository != nil {
		mux.HandleFunc("PUT /v1/backup-repository-webdav-register/{id}", backupWebDAVRegistrationHandler(agentID, operations.RegisterWebDAVRepository))
	}
	if operations.NativeBackupNode != nil {
		mux.HandleFunc("PUT /v1/native-backup-node/{id}", nativeBackupNodeHandler(agentID, operations.NativeBackupNode))
	}
	if operations.TestFTPSConnection != nil {
		mux.HandleFunc("PUT /v1/backup-repository-ftps-test/{id}", backupFTPSTestHandler(agentID, operations.TestFTPSConnection))
	}
	if operations.RegisterFTPSRepository != nil {
		mux.HandleFunc("PUT /v1/backup-repository-ftps-register/{id}", backupFTPSRegistrationHandler(agentID, operations.RegisterFTPSRepository))
	}
	if operations.TestRsyncConnection != nil {
		mux.HandleFunc("PUT /v1/backup-repository-rsync-test/{id}", backupRsyncTestHandler(agentID, operations.TestRsyncConnection))
	}
	if operations.RegisterRsyncRepository != nil {
		mux.HandleFunc("PUT /v1/backup-repository-rsync-register/{id}", backupRsyncRegistrationHandler(agentID, operations.RegisterRsyncRepository))
	}
	if operations.UpdateReceiver != nil {
		deliver := updateDeliveryHandler(agentID, operations.UpdateReceiver)
		mux.HandleFunc("GET /v1/updates/{id}", deliver)
		mux.HandleFunc("PUT /v1/updates/{id}", deliver)
		mux.HandleFunc("PUT /v1/updates/{id}/plan", nodeUpdatePlanHandler(agentID, operations.UpdateReceiver))
		if operations.UpdateReceiver.BootUpdatesAvailable() {
			mux.HandleFunc("PUT /v1/updates/{id}/stream", liveRolloutHandler(agentID, compute.StreamRollout))
			mux.HandleFunc("PUT /v1/updates/{id}/move", nodeRolloutHandler(agentID))
			mux.HandleFunc("PUT /v1/updates/{id}/boot", nodeBootUpdateHandler(agentID, operations.UpdateReceiver))
		}
	}
	// Limit concurrent native reads even if the manager is restarted or has several replicas.
	slots := make(chan struct{}, 2)
	mux.HandleFunc("GET /v1/inventory", func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "Agent busy", http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 9*time.Second)
		defer cancel()
		var events chan *cluster.HAEventPage
		if operations.HAFailovers != nil {
			cursor, valid := haEventCursor(r.URL.Query())
			if !valid {
				http.Error(w, "Invalid HA event cursor", http.StatusBadRequest)
				return
			}
			events = make(chan *cluster.HAEventPage, 1)
			go func() {
				probe, stop := context.WithTimeout(ctx, 4*time.Second)
				defer stop()
				page, err := operations.HAFailovers(probe, agentID, cursor)
				if err != nil || (page != nil && !page.Valid(agentID, cursor)) {
					page = nil
				}
				events <- page
			}()
		}
		var quorum chan string
		if operations.QuorumObservation != nil && verifiedControllerTLS(r) {
			quorum = make(chan string, 1)
			go func() {
				probe, stop := context.WithTimeout(ctx, 6*time.Second)
				defer stop()
				observation := operations.QuorumObservation(probe, agentID)
				if observation.Valid() && probe.Err() == nil {
					quorum <- observation.State
				} else {
					quorum <- ""
				}
			}()
		}
		result, err := inventory(ctx)
		if err != nil || result.Validate() != nil {
			http.Error(w, "Host inventory unavailable", http.StatusServiceUnavailable)
			return
		}
		if quorum != nil {
			select {
			case result.QuorumState = <-quorum:
			case <-ctx.Done():
			}
		}
		if events != nil {
			select {
			case result.HAFailovers = <-events:
			case <-ctx.Done():
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})
	vmSlot := make(chan struct{}, 1)
	if operations.PreviewDiskImport != nil {
		mux.HandleFunc("PUT /v1/disk-imports/{id}/preview", operationHandler(agentID, make(chan struct{}, 2), "invalid_vm_import",
			operations.PreviewDiskImport, func(id string, input DiskImportQuery) bool {
				return id == agentID && input.Export.HostID == "" && input.Export.MatchesName(input.Name)
			}))
	}
	if operations.ImportVM != nil {
		mux.HandleFunc("PUT /v1/disk-imports/{id}", operationHandler(agentID, make(chan struct{}, 1), "invalid_vm_import",
			operations.ImportVM, func(id string, input compute.VMImportSpec) bool { return input.Valid(id) }))
		registerVMImportArchives(mux, agentID)
		registerDiskUploads(mux, agentID)
	}
	if operations.ExportVM != nil {
		mux.HandleFunc("PUT /v1/vm-exports/{id}", operationHandler(agentID, make(chan struct{}, 1), "invalid_vm_export",
			operations.ExportVM, func(_ string, input compute.VMExportSpec) bool { return input.Valid() }))
	}
	if operations.OpenVMExport != nil {
		mux.HandleFunc("GET /v1/vm-exports/{id}", exportArchiveHandler(agentID, operations.OpenVMExport))
	}
	if operations.MoveVMStorage != nil {
		mux.HandleFunc("PUT /v1/vm-storage-moves/{id}", operationHandler(agentID, make(chan struct{}, 2), "invalid_vm_storage_move",
			operations.MoveVMStorage, func(id string, input compute.StorageMoveSpec) bool { return input.Valid(id) }))
	}
	if operations.BrowseISO != nil {
		mux.HandleFunc("PUT /v1/iso-library/{id}", operationHandler(agentID, make(chan struct{}, 2), "iso_library_invalid",
			operations.BrowseISO, func(id string, input compute.ISOLibraryRequest) bool { return id == agentID && input.Valid() }))
	}
	if operations.VerifyISOShare != nil {
		mux.HandleFunc("PUT /v1/iso-shares/{id}", timedOperationHandler(agentID, make(chan struct{}, 1), "iso_library_invalid",
			operations.VerifyISOShare, func(id string, input compute.ISOShareRequest) bool { return id == agentID && input.Valid() }, compute.ISOShareTimeout))
	}
	if createVM != nil {
		mux.HandleFunc("PUT /v1/vms/{id}", operationHandler(agentID, vmSlot, "invalid_vm", createVM,
			func(id string, input VMRequest) bool { return input.Valid(id) }))
	}
	if operations.SSHAccess != nil {
		mux.HandleFunc("PUT /v1/ssh-access/{id}", sshAccessHandler(agentID, operations.SSHAccess))
	}
	if operations.QuorumObservation != nil {
		mux.HandleFunc("GET /v1/quorum/{id}", quorumObservationHandler(agentID, operations.QuorumObservation))
	}
	if operations.QuorumRecovery != nil {
		mux.HandleFunc("PUT /v1/quorum-recovery/{id}", quorumRecoveryHandler(agentID, operations.QuorumRecovery,
			func(struct{}) bool { return true }, 12*time.Second))
	}
	if operations.VerifyQuorumRecovery != nil {
		mux.HandleFunc("PUT /v1/quorum-recovery/{id}/verify", quorumRecoveryHandler(agentID, operations.VerifyQuorumRecovery,
			RecoveryVerificationRequest.Valid, 18*time.Second))
	}
	if operations.QuorumMembership != nil {
		mux.HandleFunc("PUT /v1/quorum-membership/{id}", quorumMembershipHandler(agentID, operations.QuorumMembership))
	}
	if operations.QuorumProvision != nil {
		mux.HandleFunc("PUT /v1/quorum-provision/{id}", quorumProvisionHandler(agentID, operations.QuorumProvision))
	}
	if operations.QuorumCertificates != nil {
		mux.HandleFunc("PUT /v1/quorum-certificates/{id}", quorumCertificateHandler(agentID, operations.QuorumCertificates))
	}
	if operations.HostRestart != nil {
		mux.HandleFunc("PUT /v1/host-restarts/{id}", hostRestartHandler(agentID, operations.HostRestart))
	}
	if operations.PowerVM != nil {
		mux.HandleFunc("PUT /v1/vms/{id}/power", operationHandler(agentID, vmSlot, "invalid_vm_power", operations.PowerVM,
			func(_ string, input PowerInput) bool { return input.Valid() }))
	}
	if operations.ShutdownProgress != nil {
		mux.HandleFunc("PUT /v1/vms/{id}/shutdown-progress", operationHandler(agentID, make(chan struct{}, 4),
			"invalid_vm_power", operations.ShutdownProgress,
			func(_ string, input PowerInput) bool { return input.Valid() && input.Action == compute.PowerShutdown }))
	}
	if operations.EditVM != nil {
		mux.HandleFunc("PUT /v1/vms/{id}/configuration", operationHandler(agentID, vmSlot, "invalid_vm_edit",
			operations.EditVM, func(id string, input VMEditInput) bool { return input.Valid(id) }))
	}
	if operations.ResizeVMDisk != nil {
		mux.HandleFunc("PUT /v1/vms/{id}/disk-resize", operationHandler(agentID, vmSlot, "invalid_vm_disk_resize",
			operations.ResizeVMDisk, func(_ string, input DiskResizeInput) bool { return input.Valid() }))
	}
	if operations.SetVMDiskLimits != nil {
		mux.HandleFunc("PUT /v1/vms/{id}/disk-limits", operationHandler(agentID, vmSlot, "invalid_vm_disk_limits",
			operations.SetVMDiskLimits, func(_ string, input DiskLimitsInput) bool { return input.Valid() }))
	}
	if operations.DeleteVM != nil {
		mux.HandleFunc("PUT /v1/vms/{id}/deletion", operationHandler(agentID, vmSlot, "invalid_vm_delete",
			operations.DeleteVM, func(_ string, input VMDeleteInput) bool { return input.Valid() }))
	}
	if operations.ContainerJob != nil {
		mux.HandleFunc("PUT /v1/container-jobs/{id}", operationHandler(agentID, make(chan struct{}, 2),
			"invalid_container", operations.ContainerJob, func(id string, input container.JobInput) bool { return input.Valid(id) }))
	}
	if finishInstallation != nil {
		mux.HandleFunc("PUT /v1/vms/{id}/finish-installation", operationHandler(agentID, vmSlot, "invalid_installation", finishInstallation,
			func(_ string, input FinishInstallationInput) bool { return input.Valid() }))
	}
	if verifyUbuntu != nil {
		mux.HandleFunc("PUT /v1/vms/{id}/verify-ubuntu-install", operationHandler(agentID, vmSlot, "invalid_installation", verifyUbuntu,
			func(_ string, _ UbuntuVerification) bool { return true }))
	}
	if openConsole != nil {
		for _, kind := range []ConsoleKind{SerialConsole, GraphicalConsole} {
			mux.HandleFunc("GET /v1/vms/{id}/"+string(kind), consoleHandler(agentID, kind, openConsole))
		}
	}
	if operations.ConsolePreview != nil {
		mux.HandleFunc("GET /v1/vms/{id}/console-preview", consolePreviewHandler(agentID, operations.ConsolePreview))
	}
	if operations.HostConsole != nil {
		mux.HandleFunc("GET /v1/host-console", hostConsoleHandler(agentID, operations.HostConsole))
	}
	networkSlot := make(chan struct{}, 1)
	if operations.PortMirrors.List != nil && operations.PortMirrors.Preview != nil &&
		operations.PortMirrors.Apply != nil && operations.PortMirrors.Stop != nil {
		mux.HandleFunc("PUT /v1/network/mirrors/{id}/status",
			operationHandler(agentID, networkSlot, "invalid_port_mirror", operations.PortMirrors.List,
				func(id string, _ struct{}) bool { return id == agentID }))
		mux.HandleFunc("PUT /v1/network/mirrors/{id}/preview",
			operationHandler(agentID, networkSlot, "invalid_port_mirror", operations.PortMirrors.Preview,
				func(id string, request network.PortMirror) bool { return request.ID == id && request.Valid() }))
		mux.HandleFunc("PUT /v1/network/mirrors/{id}",
			operationHandler(agentID, networkSlot, "invalid_port_mirror", operations.PortMirrors.Apply,
				func(id string, plan network.PortMirrorPlan) bool { return plan.ID == id && plan.Valid() }))
		mux.HandleFunc("PUT /v1/network/mirrors/{id}/stop",
			operationHandler(agentID, networkSlot, "invalid_port_mirror", operations.PortMirrors.Stop,
				func(string, struct{}) bool { return true }))
	}
	if operations.Uplinks.Read != nil && operations.Uplinks.Preview != nil && operations.Uplinks.Apply != nil {
		mux.HandleFunc("PUT /v1/network/uplinks/{id}/status",
			operationHandler(agentID, networkSlot, "invalid_uplink", operations.Uplinks.Read,
				func(string, struct{}) bool { return true }))
		mux.HandleFunc("PUT /v1/network/uplinks/{id}/preview",
			operationHandler(agentID, networkSlot, "invalid_uplink", operations.Uplinks.Preview,
				func(_ string, input network.UplinkChange) bool { return input.Valid() }))
		mux.HandleFunc("PUT /v1/network/uplinks/{id}",
			operationHandler(agentID, networkSlot, "invalid_uplink", operations.Uplinks.Apply,
				func(id string, input network.UplinkPlan) bool {
					return input.Valid() && (input.After == nil || input.After.Operation == id)
				}))
	}
	if lan := operations.SharedLAN; lan.Status != nil && lan.Preview != nil && lan.Apply != nil &&
		lan.Confirm != nil && lan.Rollback != nil {
		mux.HandleFunc("PUT /v1/network/shared-lan/{id}/status",
			sharedLANController(operationHandler(agentID, make(chan struct{}, 1), "invalid_shared_lan", lan.Status,
				func(id string, _ struct{}) bool { return id == agentID })))
		mux.HandleFunc("PUT /v1/network/shared-lan/{id}/preview",
			sharedLANController(operationHandler(agentID, networkSlot, "invalid_shared_lan", lan.Preview,
				func(id string, vlan uint16) bool { return id == agentID && vlan >= 2 && vlan <= network.MaxVLAN })))
		mux.HandleFunc("PUT /v1/network/shared-lan/{id}/apply",
			sharedLANController(timedOperationHandler(agentID, networkSlot, "invalid_shared_lan", lan.Apply,
				func(id string, input SharedLANApply) bool { return id == agentID && input.Valid() }, sharedLANOperationTimeout)))
		mux.HandleFunc("PUT /v1/network/shared-lan/{id}/confirm",
			sharedLANConfirmHandler(agentID, networkSlot, lan.Confirm))
		mux.HandleFunc("PUT /v1/network/shared-lan/{id}/rollback",
			sharedLANController(timedOperationHandler(agentID, networkSlot, "invalid_shared_lan", lan.Rollback,
				func(string, struct{}) bool { return true }, sharedLANOperationTimeout)))
	}
	if planPortGroup != nil && applyPortGroup != nil {
		mux.HandleFunc("PUT /v1/network/port-groups/{id}/preview",
			operationHandler(agentID, networkSlot, "invalid_port_group", planPortGroup,
				func(_ string, input PortGroupChange) bool { return input.Valid() }))
		mux.HandleFunc("PUT /v1/network/port-groups/{id}",
			operationHandler(agentID, networkSlot, "invalid_port_group", applyPortGroup,
				func(_ string, input PortGroupPlan) bool { return input.Valid() }))
	}
	if operations.VXLAN.Preview != nil && operations.VXLAN.Apply != nil {
		mux.HandleFunc("PUT /v1/network/vxlan/{id}/preview",
			operationHandler(agentID, networkSlot, "invalid_vxlan", operations.VXLAN.Preview,
				func(_ string, input VXLANChange) bool { return input.Valid() }))
		mux.HandleFunc("PUT /v1/network/vxlan/{id}",
			operationHandler(agentID, networkSlot, "invalid_vxlan", operations.VXLAN.Apply,
				func(_ string, input network.VXLANPlan) bool { return input.Valid() }))
	}
	if operations.Docker != nil {
		mux.HandleFunc("PUT /v1/vms/{id}/docker", timedOperationHandler(agentID, make(chan struct{}, 4), "invalid_docker_request", operations.Docker, func(_ string, r compute.DockerRequest) bool { return r.Valid() }, 30*time.Second))
	}
	if operations.VMGuestAgent != nil {
		mux.HandleFunc("PUT /v1/vms/{id}/guest-agent",
			timedOperationHandler(agentID, make(chan struct{}, 8), "vm_not_found", operations.VMGuestAgent,
				func(_ string, _ struct{}) bool { return true }, 5*time.Second))
	}
	if operations.VMBackupTracking != nil {
		mux.HandleFunc("PUT /v1/vms/{id}/backup-tracking",
			timedOperationHandler(agentID, make(chan struct{}, 4), "vm_not_found", operations.VMBackupTracking,
				func(_ string, _ struct{}) bool { return true }, 8*time.Second))
	}
	if operations.ResetVMBackupTracking != nil {
		mux.HandleFunc("PUT /v1/vms/{id}/backup-tracking/reset",
			timedOperationHandler(agentID, make(chan struct{}, 2), "invalid_vm_backup_tracking_reset", operations.ResetVMBackupTracking,
				func(vm string, input compute.BackupTrackingReset) bool { return input.Valid(vm) }, 15*time.Second))
	}
	if operations.VXLAN.Inspect != nil {
		statusSlots := make(chan struct{}, 2)
		mux.HandleFunc("PUT /v1/network/vxlan/{id}/status",
			operationHandler(agentID, statusSlots, "invalid_vxlan", operations.VXLAN.Inspect,
				func(_ string, input VXLANStatusRequest) bool { return input.Valid() }))
	}
	if operations.InspectRecoveryDisk != nil {
		mux.HandleFunc("PUT /v1/storage/{id}/recovery-disk-analysis", recoveryDiskAnalysisHandler(agentID, operations.InspectRecoveryDisk))
	}
	if operations.BackupMount != nil {
		mux.HandleFunc("PUT /v1/storage/{id}/backup-point-mounts", backupMountHandler(agentID, operations.BackupMount))
	}
	if operations.BrowseRecoveryDisk != nil {
		browse := recoveryDiskBrowseHandler(agentID, operations.BrowseRecoveryDisk)
		mux.HandleFunc("PUT /v1/storage/{id}/recovery-disk-files", browse)
		mux.HandleFunc("PUT /v1/storage/{id}/backup-point-files", browse)
	}
	if operations.PrepareRecoveryDownload != nil && operations.OpenRecoveryDownload != nil {
		prepare := recoveryDownloadPreparationHandler(agentID, operations.PrepareRecoveryDownload)
		mux.HandleFunc("PUT /v1/storage/{id}/recovery-disk-file-export", prepare)
		mux.HandleFunc("PUT /v1/storage/{id}/backup-point-file-export", prepare)
		mux.HandleFunc("GET /v1/recovery-files/{id}", recoveryDownloadHandler(agentID, operations.OpenRecoveryDownload))
	}
	if operations.ReadRecoveryDisks != nil {
		mux.HandleFunc("PUT /v1/storage/{id}/recovery-disks",
			timedOperationHandler(agentID, make(chan struct{}, 1), "invalid_recovery_disks", operations.ReadRecoveryDisks,
				func(id string, _ struct{}) bool { return id == agentID }, 12*time.Second))
	}
	if operations.ReadZFSDatasets != nil {
		mux.HandleFunc("PUT /v1/storage/{id}/zfs-datasets",
			timedOperationHandler(agentID, make(chan struct{}, 2), "invalid_zfs_pool", operations.ReadZFSDatasets,
				func(id string, input ZFSPoolQuery) bool {
					return id == agentID && storage.ValidZFSGUID(input.PoolGUID)
				}, 12*time.Second))
	}
	if operations.ChangeZFSDataset != nil {
		mux.HandleFunc("PUT /v1/storage/{id}/zfs-dataset-change",
			operationHandler(agentID, make(chan struct{}, 1), "invalid_zfs_change", operations.ChangeZFSDataset,
				func(_ string, input storage.ZFSChange) bool { return input.Valid() }))
	}
	if operations.ChangeMultipathPath != nil {
		mux.HandleFunc("PUT /v1/storage/{id}/multipath-path",
			operationHandler(agentID, make(chan struct{}, 1), "invalid_multipath_change", operations.ChangeMultipathPath,
				func(_ string, input storage.MultipathPathChange) bool { return input.Valid() }))
	}
	if operations.ReadZFSScrub != nil {
		mux.HandleFunc("PUT /v1/storage/{id}/zfs-scrub-status",
			timedOperationHandler(agentID, make(chan struct{}, 2), "invalid_zfs_pool", operations.ReadZFSScrub,
				func(id string, input ZFSPoolQuery) bool {
					return id == agentID && storage.ValidZFSGUID(input.PoolGUID)
				}, 12*time.Second))
	}
	if operations.ScrubZFS != nil {
		mux.HandleFunc("PUT /v1/storage/{id}/zfs-scrub",
			operationHandler(agentID, make(chan struct{}, 1), "invalid_zfs_pool", operations.ScrubZFS,
				func(_ string, input ZFSPoolQuery) bool { return storage.ValidZFSGUID(input.PoolGUID) }))
	}
	if operations.ReadZFSPoolCandidates != nil {
		mux.HandleFunc("PUT /v1/storage/{id}/zfs-pool-candidates",
			timedOperationHandler(agentID, make(chan struct{}, 1), "invalid_zfs_pool_create", operations.ReadZFSPoolCandidates,
				func(id string, _ struct{}) bool { return id == agentID }, 26*time.Second))
	}
	if operations.CreateZFSPool != nil {
		mux.HandleFunc("PUT /v1/storage/{id}/zfs-pool-create",
			operationHandler(agentID, make(chan struct{}, 1), "invalid_zfs_pool_create", operations.CreateZFSPool,
				func(_ string, input storage.ZFSPoolCreatePlan) bool { return input.Valid() }))
	}
	if operations.ListLocalDatastores != nil {
		mux.HandleFunc("PUT /v1/storage/{id}/local-datastores",
			timedOperationHandler(agentID, make(chan struct{}, 1), "invalid_local_datastore_change", operations.ListLocalDatastores,
				func(id string, _ struct{}) bool { return id == agentID }, 26*time.Second))
	}
	if operations.ChangeLocalDatastore != nil {
		mux.HandleFunc("PUT /v1/storage/{id}/local-datastore-change",
			timedOperationHandler(agentID, make(chan struct{}, 1), "invalid_local_datastore_change", operations.ChangeLocalDatastore,
				func(_ string, input storage.LocalDatastoreChange) bool { return input.Valid() }, LocalDatastoreTimeout))
	}
	if operations.ISOPeer != nil && operations.ISOPeer.replica != nil {
		operations.ISOPeer.registerReplicas(mux, agentID)
	}
	if importer != nil {
		mux.HandleFunc("PUT /v1/isos/{id}", isoHandler(agentID, importer))
		mux.HandleFunc("PUT /v1/iso-library/{id}/remove", operationHandler(agentID, vmSlot, "iso_library_invalid",
			func(ctx context.Context, _ string, ref compute.ExternalISO) (ISODeleteResult, error) {
				return removeLibraryISO(ctx, ref, importer)
			}, func(id string, ref compute.ExternalISO) bool { return id == agentID && ref.Removable() }))
		registerISOUploads(mux, agentID, importer)
		if operations.ISOPeer != nil {
			operations.ISOPeer.register(mux, agentID, importer)
		}
		if finishInstallation != nil {
			clean := func(ctx context.Context, vmID string, ref media.CacheReference) (media.CacheDisposition, error) {
				return cleanupISO(ctx, vmID, ref, compute.DefinitionsDir, importer)
			}
			mux.HandleFunc("PUT /v1/vms/{id}/cleanup-iso", operationHandler(agentID, vmSlot, "invalid_iso", clean,
				func(_ string, ref media.CacheReference) bool { return ref.Valid() }))
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		provided, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		providedDigest := sha256.Sum256([]byte(provided))
		if !found || len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare(providedDigest[:], tokenDigest[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}), nil
}

func haEventCursor(values url.Values) (cluster.HAEventCursor, bool) {
	clusterID, quorumID, after := values.Get("haCluster"), values.Get("haQuorum"), values.Get("haAfter")
	if clusterID == "" && quorumID == "" && after == "" {
		return cluster.HAEventCursor{}, true
	}
	revision, err := strconv.ParseInt(after, 10, 64)
	cursor := cluster.HAEventCursor{ClusterID: clusterID, QuorumID: quorumID, Revision: revision}
	return cursor, err == nil && len(values["haCluster"]) == 1 && len(values["haQuorum"]) == 1 && len(values["haAfter"]) == 1 && cursor.Valid()
}

func operationHandler[T, R any](agentID string, slot chan struct{}, invalid string,
	perform func(context.Context, string, T) (R, error), validate func(string, T) bool,
) http.HandlerFunc {
	return timedOperationHandler(agentID, slot, invalid, perform, validate, 32*time.Second)
}

func timedOperationHandler[T, R any](agentID string, slot chan struct{}, invalid string,
	perform func(context.Context, string, T) (R, error), validate func(string, T) bool, timeout time.Duration,
) http.HandlerFunc {
	return boundedOperationHandler(agentID, slot, invalid, perform, validate, timeout, 24*1024)
}

func boundedOperationHandler[T, R any](agentID string, slot chan struct{}, invalid string,
	perform func(context.Context, string, T) (R, error), validate func(string, T) bool, timeout time.Duration, limit int64,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-BBHyper-Agent-ID") != agentID {
			writeVM(w, http.StatusConflict, VMError{"host_identity"})
			return
		}
		contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || contentType != "application/json" {
			writeVM(w, http.StatusBadRequest, VMError{invalid})
			return
		}
		body := http.MaxBytesReader(w, r.Body, limit)
		defer body.Close()
		var request T
		if sensitive, ok := any(&request).(interface{ Clear() }); ok {
			defer sensitive.Clear()
		}
		decoder := json.NewDecoder(body)
		decoder.DisallowUnknownFields()
		if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF {
			writeVM(w, http.StatusBadRequest, VMError{invalid})
			return
		}
		id := r.PathValue("id")
		if !ValidID(id) || !validate(id, request) {
			writeVM(w, http.StatusBadRequest, VMError{invalid})
			return
		}
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		default:
			writeVM(w, http.StatusServiceUnavailable, VMError{"host_busy"})
			return
		}
		if timeout > 32*time.Second {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout + 5*time.Second))
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		result, err := perform(ctx, id, request)
		var failure VMError
		switch {
		case err == nil:
			writeVM(w, http.StatusOK, result)
		case errors.As(err, &failure):
			writeVM(w, http.StatusConflict, failure)
		default:
			writeVM(w, http.StatusServiceUnavailable, VMError{"host_unavailable"})
		}
	}
}

func writeVM(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/catalog"
	"virtualization-platform/backend/config"
	"virtualization-platform/backend/features"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backend/nodejoin"
	"virtualization-platform/backend/nodepreflight"
	"virtualization-platform/backend/nodepreflight/bmcinstall"
	"virtualization-platform/backend/notifications"
	"virtualization-platform/backend/updatecenter"
)

type Server struct {
	federated       *federation
	log             *slog.Logger
	updates         *updatecenter.Service
	db              *pgxpool.Pool
	redis           *redis.Client
	auth            *auth.Service
	catalog         features.Registry
	inventory       *inventory.Service
	jobs            *jobs.Service
	osCatalog       *catalog.Service
	notifications   *notifications.Service
	nodeInspector   nodeInspector
	localAgent      *config.LocalAgent
	origin          string
	secure          bool
	isoUploadSlots  chan struct{}
	bmcInspectSlots chan struct{}
	bmcInstaller    *bmcinstall.Service
}

func New(log *slog.Logger, db *pgxpool.Pool, redisClient *redis.Client, authentication *auth.Service,
	features features.Registry, inventoryService *inventory.Service, jobService *jobs.Service, osCatalog *catalog.Service,
	notificationService *notifications.Service, localAgent *config.LocalAgent, publicOrigin string, secureCookies bool,
	bmcInstaller *bmcinstall.Service, updateServices ...*updatecenter.Service) *Server {
	var updateService *updatecenter.Service
	if len(updateServices) > 0 {
		updateService = updateServices[0]
	}
	return &Server{
		updates: updateService,
		log:     log, db: db, redis: redisClient, auth: authentication, catalog: features,
		origin: publicOrigin, secure: secureCookies, inventory: inventoryService, jobs: jobService, osCatalog: osCatalog, localAgent: localAgent,
		isoUploadSlots:  make(chan struct{}, 8),
		bmcInspectSlots: make(chan struct{}, 2),
		bmcInstaller:    bmcInstaller,
		notifications:   notificationService, nodeInspector: nodepreflight.New(),
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "live"})
	})
	mux.HandleFunc("GET /health/ready", s.healthReady)
	mux.HandleFunc("GET /api/v1/session", s.getSession)
	mux.HandleFunc("GET /api/v1/cross-cluster/{id}", s.crossCluster)
	mux.HandleFunc("POST /api/v1/cross-cluster/{id}", s.crossCluster)
	mux.HandleFunc("GET /api/v1/audit", s.listAudit)
	mux.HandleFunc("GET /api/v1/identity/users", s.getLocalAccounts)
	mux.HandleFunc("GET /api/v1/identity/access", s.inventoryAccess)
	mux.HandleFunc("GET /api/v1/identity/users/{id}/access", s.inventoryAccess)
	mux.HandleFunc("PATCH /api/v1/identity/users/{id}/access", s.changeInventoryAccess)
	mux.HandleFunc("POST /api/v1/identity/users", s.createLocalAccount)
	mux.HandleFunc("PATCH /api/v1/identity/users/{id}", s.changeLocalAccount)
	mux.HandleFunc("POST /api/v1/identity/roles", s.saveCustomRole)
	mux.HandleFunc("PATCH /api/v1/identity/roles/{id}", s.saveCustomRole)
	mux.HandleFunc("DELETE /api/v1/identity/roles/{id}", s.deleteCustomRole)
	mux.HandleFunc("POST /api/v1/setup", s.bootstrap)
	mux.HandleFunc("POST /api/v1/login", s.login)
	mux.HandleFunc("GET /api/v1/oidc/start", s.startFederation)
	mux.HandleFunc("GET /api/v1/oidc/callback", s.finishFederation)
	mux.HandleFunc("POST /api/v1/logout", s.logout)
	mux.HandleFunc("GET /api/v1/features", s.listFeatures)
	s.registerUpdates(mux)
	mux.HandleFunc("GET /api/v1/inventory", s.getInventory)
	mux.HandleFunc("POST /api/v1/hosts/{id}/support-bundle", s.downloadHostSupportBundle)
	mux.HandleFunc("GET /api/v1/hardware/disks", s.getPhysicalDisks)
	mux.HandleFunc("GET /api/v1/hardware/disks/{host}/{disk}/metrics", s.getPhysicalDiskHistory)
	mux.HandleFunc("GET /api/v1/hosts/{id}/storage/recovery-disks", s.getRecoveryDisks)
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage/recovery-disk-analysis", s.inspectRecoveryDisk)
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage/recovery-disk-files", s.browseRecoveryDisk)
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage/recovery-disk-file-export", s.prepareRecoveryDownload)
	mux.HandleFunc("GET /api/v1/recovery-files/{id}", s.downloadRecoveryFile)
	mux.HandleFunc("GET /api/v1/hosts/{id}/storage/zfs/{pool}/datasets", s.getZFSDatasets)
	mux.HandleFunc("GET /api/v1/hosts/{id}/storage/zfs/{pool}/metrics", s.getZFSPoolHistory)
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage/zfs/{pool}/dataset-changes", s.submitZFSChange)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-zfs-change", s.resumeZFSChange)
	mux.HandleFunc("GET /api/v1/hosts/{id}/storage/zfs/{pool}/scrub", s.getZFSScrub)
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage/zfs/{pool}/scrub", s.submitZFSScrub)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-zfs-scrub", s.resumeZFSScrub)
	mux.HandleFunc("GET /api/v1/hosts/{id}/storage/zfs/pool-candidates", s.getZFSPoolCandidates)
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage/zfs/pools", s.submitZFSPoolCreation)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-zfs-pool-create", s.resumeZFSPoolCreation)
	mux.HandleFunc("POST /api/v1/jobs/{id}/close-zfs-pool-recovery", s.closeZFSPoolRecovery)
	mux.HandleFunc("GET /api/v1/hosts/{id}/storage/local-datastores", s.getLocalDatastores)
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage/local-datastores", s.submitLocalDatastoreChange)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-local-datastore-change", s.resumeLocalDatastoreChange)
	mux.HandleFunc("GET /api/v1/inventory/{id}/metrics", s.getMetricHistory)
	mux.HandleFunc("GET /metrics", s.scrapeMetrics)
	mux.HandleFunc("GET /api/v1/tokens", s.apiTokens)
	mux.HandleFunc("POST /api/v1/tokens", s.apiTokens)
	mux.HandleFunc("POST /api/v1/tokens/{id}/revoke", s.apiTokens)
	mux.HandleFunc("GET /api/v1/metrics/tokens", s.listMetricTokens)
	mux.HandleFunc("POST /api/v1/metrics/tokens", s.createMetricToken)
	mux.HandleFunc("POST /api/v1/metrics/tokens/{id}/revoke", s.revokeMetricToken)
	mux.HandleFunc("POST /api/v1/hosts", s.registerHost)
	mux.HandleFunc("GET /api/v1/nodes/local-pairing", s.localPairing)
	mux.HandleFunc("POST /api/v1/nodes/local-token", s.localToken)
	mux.HandleFunc("POST /api/v1/nodes/local-pairing", s.localPairing)
	mux.HandleFunc("POST /api/v1/nodes/pair-cluster", s.pairCluster)
	mux.HandleFunc("GET /api/v1/backup-hosts", s.getBackupHosts)
	mux.HandleFunc("GET /api/v1/self-service", s.selfService)
	mux.HandleFunc("POST /api/v1/self-service", s.selfService)
	mux.HandleFunc("GET /api/v1/self-service/{user}", s.selfService)
	mux.HandleFunc("PUT /api/v1/self-service/{user}", s.selfService)
	mux.HandleFunc("GET /api/v1/backup-namespaces", s.namespaceMembers)
	mux.HandleFunc("PUT /api/v1/backup-namespaces", s.namespaceMembers)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-repositories", s.getBackupCatalog)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/s3/test", s.testS3Connection)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/s3", s.registerS3Repository)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/sftp/test", s.testSFTPConnection)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/sftp", s.registerSFTPRepository)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/nfs/test", s.testNFSConnection)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/nfs", s.registerNFSRepository)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/smb/test", s.testSMBConnection)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/smb", s.registerSMBRepository)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-repositories/local/storage", s.listLocalBackupStorage)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/local/test", s.testLocalRepository)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/local", s.registerLocalRepository)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/webdav/test", s.testWebDAVConnection)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/webdav", s.registerWebDAVRepository)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-node", s.configureNativeBackupNode)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-node", s.configureNativeBackupNode)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/ftps/test", s.testFTPSConnection)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/ftps", s.registerFTPSRepository)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/rsync/test", s.testRsyncConnection)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/rsync", s.registerRsyncRepository)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-repositories/{repository}/points", s.getBackupCatalog)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/test-results", s.getBackupCatalog)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/verifications", s.getBackupVerificationHistory)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/verifications", s.submitBackupVerification)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/{repository}/retention/preview", s.previewBackupRetention)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-repositories/{repository}/retention/jobs", s.getBackupRetentionHistory)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/{repository}/retention/jobs", s.submitBackupRetention)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-repositories/{repository}/retention/policies", s.getBackupRetentionPolicies)
	mux.HandleFunc("PUT /api/v1/hosts/{id}/backup-repositories/{repository}/retention/policies", s.saveBackupRetentionPolicy)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-backup-retention", s.resumeBackupRetention)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-source-vms", s.getBackupSourceVMs)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-repositories/{repository}/creations", s.getBackupCreationHistory)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/{repository}/creations", s.submitBackupCreation)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-restore-target", s.getBackupRestoreTarget)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-backup-replacement", s.resumeBackupReplacement)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-disk-restore-targets", s.getBackupDiskRestoreTargets)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/restores", s.getBackupRestoreHistory)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/restores", s.submitBackupRestore)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/disk-restores", s.getBackupDiskRestoreHistory)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/disk-restores", s.submitBackupDiskRestore)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/files", s.browseRecoveryDisk)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/mount", s.backupMount)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/file-export", s.prepareRecoveryDownload)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/file-preparations", s.getBackupFilePreparationHistory)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/file-preparations", s.submitBackupFilePreparation)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/checks", s.getBackupCheckHistory)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/checks", s.submitBackupCheck)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/copies", s.getBackupCopyHistory)
	mux.HandleFunc("POST /api/v1/hosts/{id}/backup-repositories/{repository}/points/{point}/copies", s.submitBackupCopy)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-check-schedules", s.getBackupCheckSchedules)
	mux.HandleFunc("GET /api/v1/hosts/{id}/protection", s.protection)
	mux.HandleFunc("PUT /api/v1/hosts/{id}/protection/{vm}", s.protection)
	mux.HandleFunc("GET /api/v1/hosts/{id}/backup-plans", s.getBackupPlans)
	mux.HandleFunc("PUT /api/v1/hosts/{id}/backup-repositories/{repository}/backup-plans/{vm}", s.saveBackupPlan)
	mux.HandleFunc("GET /api/v1/hosts/{id}/snapshot-plans", s.getFilesystemSnapshotPlans)
	mux.HandleFunc("GET /api/v1/hosts/{id}/snapshot-sources", s.getFilesystemSnapshotSources)
	mux.HandleFunc("PUT /api/v1/hosts/{id}/snapshot-plans/{vm}", s.saveFilesystemSnapshotPlan)
	mux.HandleFunc("GET /api/v1/hosts/{id}/snapshot-plans/{vm}/generations", s.getFilesystemSnapshotGenerations)
	mux.HandleFunc("GET /api/v1/hosts/{id}/vms/{vm}/snapshots", s.getVMFilesystemSnapshots)
	mux.HandleFunc("POST /api/v1/hosts/{id}/vms/{vm}/snapshots", s.createVMFilesystemSnapshot)
	mux.HandleFunc("POST /api/v1/jobs/{id}/filesystem-snapshot/resume", s.resumeFilesystemSnapshot)
	mux.HandleFunc("GET /api/v1/hosts/{id}/snapshot-generations/{generation}/restores", s.getFilesystemSnapshotRestores)
	mux.HandleFunc("POST /api/v1/hosts/{id}/snapshot-generations/{generation}/restores", s.submitFilesystemSnapshotRestore)
	mux.HandleFunc("POST /api/v1/jobs/{id}/filesystem-snapshot-restore/resume", s.resumeFilesystemSnapshotRestore)
	mux.HandleFunc("PUT /api/v1/hosts/{id}/backup-repositories/{repository}/check-schedules/{vm}", s.saveBackupCheckSchedule)
	mux.HandleFunc("POST /api/v1/nodes/ssh/host-key", s.probeNodeHostKey)
	mux.HandleFunc("POST /api/v1/nodes/preflights", s.inspectNode)
	mux.HandleFunc("POST /api/v1/nodes/bmc/inspect", s.inspectNodeBMC)
	mux.HandleFunc("GET /api/v1/nodes/bmc/launches", s.listBMCLaunches)
	mux.HandleFunc("POST /api/v1/nodes/bmc/launches", s.queueBMCLaunch)
	mux.HandleFunc("POST /api/v1/nodes/bmc/launches/{id}/check", s.checkBMCLaunch)
	mux.HandleFunc("GET /api/v1/nodes/bmc/placements", s.listBMCJoinPlacements)
	mux.HandleFunc("POST /api/v1/nodes/bmc/launches/{id}/profile", s.issueBMCJoin)
	mux.HandleFunc("POST /api/v1/nodes/bmc/launches/{id}/pairing-code", s.issueBMCJoinCode)
	mux.HandleFunc("GET /api/v1/nodes/pxe/placements", s.listPXEJoinPlacements)
	mux.HandleFunc("GET /api/v1/nodes/pxe/registrations", s.listPXEJoins)
	mux.HandleFunc("POST /api/v1/nodes/pxe/registrations/{id}/pairing-code", s.issuePXEJoinCode)
	mux.HandleFunc("POST /api/v1/nodes/pxe/registrations/{id}/tpm", s.issuePXETPMJoin)
	mux.HandleFunc("POST "+nodejoin.PairingPath, s.readBMCJoinCode)
	mux.HandleFunc("POST "+nodejoin.PXETPMPath, s.readPXETPMJoin)
	mux.HandleFunc("POST /api/v1/node-joins/{id}/claim", s.claimBMCJoin)
	mux.HandleFunc("GET /api/v1/bmc-installer-media/{id}/registration.img", s.getBMCRegistrationImage)
	mux.HandleFunc("GET /api/v1/nodes/preflights", s.listNodePreflights)
	mux.HandleFunc("GET /api/v1/nodes/preflights/{id}", s.readNodePreflight)
	mux.HandleFunc("POST /api/v1/nodes/preflights/{id}/stage", s.stageNodeBootstrap)
	mux.HandleFunc("POST /api/v1/nodes/preflights/{id}/enroll", s.enrollNodeBootstrap)
	mux.HandleFunc("GET /api/v1/nodes/dependencies/profile", s.getNodeDependencyProfile)
	mux.HandleFunc("POST /api/v1/nodes/preflights/{id}/dependencies", s.installNodeDependencies)
	mux.HandleFunc("POST /api/v1/hosts/{id}/refresh", s.refreshHost)
	mux.HandleFunc("POST /api/v1/hosts/{id}/restart", s.submitHostRestart)
	mux.HandleFunc("GET /api/v1/hosts/{id}/console", s.hostConsole)
	mux.HandleFunc("GET /api/v1/hosts/{id}/ssh-access", s.hostSSHAccess)
	mux.HandleFunc("GET /api/v1/hosts/{id}/network/management-gateway", s.hostManagementGateway)
	mux.HandleFunc("POST /api/v1/hosts/{id}/network/management-gateway", s.hostManagementGateway)
	mux.HandleFunc("GET /api/v1/hosts/{id}/quorum", s.getQuorumObservation)
	mux.HandleFunc("GET /api/v1/hosts/{id}/quorum-recovery", s.getQuorumRecovery)
	mux.HandleFunc("POST /api/v1/hosts/{id}/quorum-recovery/verify", s.verifyQuorumRecovery)
	mux.HandleFunc("POST /api/v1/hosts/{id}/quorum-membership", s.submitQuorumMembership)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-quorum-membership", s.resumeQuorumMembership)
	mux.HandleFunc("POST /api/v1/jobs/{id}/provision-quorum-member", s.submitQuorumProvision)
	mux.HandleFunc("POST /api/v1/jobs/{id}/quorum-certificate-requests", s.requestQuorumCertificates)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-quorum-provision", s.resumeQuorumProvision)
	mux.HandleFunc("PUT /api/v1/hosts/{id}/ssh-access", s.hostSSHAccess)
	mux.HandleFunc("POST /api/v1/hosts/{id}/vms", s.submitVM)
	mux.HandleFunc("GET /api/v1/storage-policies", s.listVMStoragePolicies)
	mux.HandleFunc("PUT /api/v1/storage-policies/{policy}", s.saveVMStoragePolicy)
	mux.HandleFunc("DELETE /api/v1/storage-policies/{policy}", s.archiveVMStoragePolicy)
	mux.HandleFunc("POST /api/v1/hosts/{id}/disk-imports/preview", s.previewVMImport)
	mux.HandleFunc("PUT /api/v1/hosts/{id}/disk-uploads/{upload}", s.diskUpload)
	mux.HandleFunc("POST /api/v1/hosts/{id}/disk-uploads/{upload}", s.diskUpload)
	mux.HandleFunc("POST /api/v1/hosts/{id}/disk-imports", s.submitVMImport)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-vm-import", s.resumeVMImport)
	mux.HandleFunc("POST /api/v1/hosts/{id}/vms/{vm}/exports", s.submitVMExport)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-vm-export", s.resumeVMExport)
	mux.HandleFunc("POST /api/v1/hosts/{id}/vms/{vm}/storage-moves", s.submitVMStorageMove)
	mux.HandleFunc("POST /api/v1/hosts/{id}/vms/{vm}/live-storage-moves", s.submitLiveVMStorageMove)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-vm-storage-move", s.resumeVMStorageMove)
	mux.HandleFunc("GET /api/v1/hosts/{id}/vms/{vm}/local-replications", s.getLocalReplicationHistory)
	mux.HandleFunc("POST /api/v1/hosts/{id}/vms/{vm}/local-replications", s.submitLocalReplication)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-local-replication", s.resumeLocalReplication)
	mux.HandleFunc("GET /api/v1/hosts/{id}/vms/{vm}/peer-replications", s.getPeerReplicationHistory)
	mux.HandleFunc("POST /api/v1/hosts/{id}/vms/{vm}/peer-replications", s.submitPeerReplication)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-peer-replication", s.resumePeerReplication)
	mux.HandleFunc("GET /api/v1/hosts/{id}/vms/{vm}/peer-replication-plans", s.getPeerReplicationPlans)
	mux.HandleFunc("GET /api/v1/recovery/replica-points", s.getReplicaExercisePoints)
	mux.HandleFunc("POST /api/v1/recovery/replica-points/{point}/exercises", s.submitReplicaExercise)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-replica-exercise", s.resumeReplicaExercise)
	mux.HandleFunc("GET /api/v1/recovery/plans", s.getRecoveryPlans)
	mux.HandleFunc("PUT /api/v1/recovery/plans/{plan}", s.saveRecoveryPlan)
	mux.HandleFunc("GET /api/v1/recovery/plans/{plan}/replication", s.getRecoveryReplicationSchedules)
	mux.HandleFunc("GET /api/v1/recovery/plans/{plan}/runs", s.getRecoveryPlanRuns)
	mux.HandleFunc("POST /api/v1/recovery/plans/{plan}/runs", s.startRecoveryPlanExercise)
	mux.HandleFunc("GET /api/v1/recovery/plan-runs/{run}", s.getRecoveryPlanRun)
	mux.HandleFunc("PUT /api/v1/hosts/{id}/vms/{vm}/peer-replication-plans/{destination}/{store}", s.savePeerReplicationPlan)
	mux.HandleFunc("GET /api/v1/hosts/{id}/vms/{vm}/local-replication-plans", s.getLocalReplicationPlans)
	mux.HandleFunc("PUT /api/v1/hosts/{id}/vms/{vm}/local-replication-plans/{destination}", s.saveLocalReplicationPlan)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-vm-live-storage-move", s.resumeLiveVMStorageMove)
	mux.HandleFunc("POST /api/v1/jobs/{id}/cancel-vm-live-storage-move", s.cancelLiveVMStorageMove)
	mux.HandleFunc("GET /api/v1/jobs/{id}/export.ova", s.downloadVMExport)
	mux.HandleFunc("POST /api/v1/hosts/{id}/iso-library", s.browseISO)
	mux.HandleFunc("POST /api/v1/hosts/{id}/iso-library/shared", s.resolveSharedISO)
	mux.HandleFunc("POST /api/v1/hosts/{id}/iso-library/delete", s.submitDeleteISOs)
	mux.HandleFunc("GET /api/v1/hosts/{id}/iso-library/hidden", s.listHiddenISOs)
	mux.HandleFunc("POST /api/v1/hosts/{id}/iso-library/hidden", s.setExternalISOHidden)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-iso-deletion", s.resumeDeleteISO)
	mux.HandleFunc("POST /api/v1/hosts/{id}/iso-uploads/{upload}", s.manageISOUpload)
	mux.HandleFunc("PUT /api/v1/hosts/{id}/iso-uploads/{upload}", s.appendISOUpload)
	mux.HandleFunc("POST /api/v1/hosts/{id}/containers", s.submitContainer)
	mux.HandleFunc("POST /api/v1/hosts/{id}/containers/{container}/operations", s.submitContainer)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-container", s.resumeContainer)
	s.registerVMPower(mux)
	mux.HandleFunc("PATCH /api/v1/hosts/{id}/vms/{vm}/configuration", s.editVM)
	mux.HandleFunc("PATCH /api/v1/hosts/{id}/vms/{vm}/network-rate", s.editVMNetworkRate)
	mux.HandleFunc("PATCH /api/v1/hosts/{id}/vms/{vm}/network-policy", s.editVMNetworkPolicy)
	mux.HandleFunc("PATCH /api/v1/hosts/{id}/vms/{vm}/network-adapters", s.editVMAdditionalNetworkAdapters)
	mux.HandleFunc("PATCH /api/v1/hosts/{id}/vms/{vm}/network-hotplug", s.editVMNetworkHotplug)
	mux.HandleFunc("PATCH /api/v1/hosts/{id}/vms/{vm}/cpu-hotplug", s.editVMCPUHotplug)
	mux.HandleFunc("PATCH /api/v1/hosts/{id}/vms/{vm}/memory-hotplug", s.editVMMemoryHotplug)
	mux.HandleFunc("PATCH /api/v1/hosts/{id}/vms/{vm}/data-disks", s.editVMDataDisks)
	mux.HandleFunc("PATCH /api/v1/vms/{vm}/configuration", s.editVM)
	mux.HandleFunc("POST /api/v1/hosts/{id}/vms/{vm}/docker", s.manageDocker)
	mux.HandleFunc("GET /api/v1/hosts/{id}/vms/{vm}/guest-agent", s.getVMGuestAgent)
	mux.HandleFunc("GET /api/v1/hosts/{id}/vms/{vm}/backup-tracking", s.getVMBackupTracking)
	mux.HandleFunc("POST /api/v1/hosts/{id}/vms/{vm}/backup-tracking/reset", s.resetVMBackupTracking)
	mux.HandleFunc("POST /api/v1/hosts/{id}/vms/{vm}/disk-resize", s.resizeVMDisk)
	mux.HandleFunc("POST /api/v1/vms/{vm}/disk-resize", s.resizeVMDisk)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-disk-resize", s.resumeDiskResize)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-vm-data-disk-transfer", s.resumeVMDataDiskTransfer)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-vm-data-disk-removal", s.resumeVMDataDiskRemoval)
	mux.HandleFunc("POST /api/v1/hosts/{id}/vms/{vm}/disk-limits", s.setVMDiskLimits)
	mux.HandleFunc("POST /api/v1/vms/{vm}/disk-limits", s.setVMDiskLimits)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-disk-limits", s.resumeDiskLimits)
	mux.HandleFunc("POST /api/v1/hosts/{id}/multipath/paths", s.submitMultipathChange)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-multipath", s.resumeMultipathChange)
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/vms/{vm}", s.deleteVM)
	mux.HandleFunc("DELETE /api/v1/vms/{vm}", s.deleteVM)
	mux.HandleFunc("POST /api/v1/jobs/{id}/resume-deletion", s.resumeVMDeletion)
	for _, kind := range []agent.ConsoleKind{agent.SerialConsole, agent.GraphicalConsole} {
		mux.HandleFunc("GET /api/v1/hosts/{id}/vms/{vm}/"+string(kind), func(w http.ResponseWriter, r *http.Request) {
			s.vmConsole(w, r, kind)
		})
	}
	mux.HandleFunc("GET /api/v1/hosts/{id}/vms/{vm}/console-preview", s.vmConsolePreview)
	mux.HandleFunc("POST /api/v1/hosts/{id}/network/port-groups/preview", s.previewPortGroup)
	mux.HandleFunc("GET /api/v1/network/addresses", s.addressPlan)
	mux.HandleFunc("POST /api/v1/network/addresses", s.addressPlan)
	mux.HandleFunc("POST /api/v1/hosts/{id}/network/port-groups", s.submitPortGroup)
	mux.HandleFunc("GET /api/v1/hosts/{id}/network/uplinks", s.getGuestUplinks)
	mux.HandleFunc("POST /api/v1/hosts/{id}/network/uplinks/preview", s.previewGuestUplink)
	mux.HandleFunc("POST /api/v1/hosts/{id}/network/uplinks", s.submitGuestUplink)
	mux.HandleFunc("GET /api/v1/hosts/{id}/network/shared-lan", s.getSharedLAN)
	mux.HandleFunc("POST /api/v1/hosts/{id}/network/shared-lan/preview", s.previewSharedLAN)
	mux.HandleFunc("POST /api/v1/hosts/{id}/network/shared-lan", s.changeSharedLAN)
	mux.HandleFunc("GET /api/v1/hosts/{id}/network/mirrors", s.getPortMirrors)
	mux.HandleFunc("POST /api/v1/hosts/{id}/network/mirrors/preview", s.previewPortMirror)
	mux.HandleFunc("POST /api/v1/hosts/{id}/network/mirrors", s.startPortMirror)
	mux.HandleFunc("POST /api/v1/hosts/{id}/network/mirrors/{mirror}/stop", s.stopPortMirror)
	mux.HandleFunc("POST /api/v1/network/shared-port-groups/preview", s.previewSharedPortGroup)
	mux.HandleFunc("POST /api/v1/network/shared-port-groups", s.submitSharedPortGroup)
	mux.HandleFunc("POST /api/v1/network/shared-port-groups/jobs/{id}/resume", s.resumeSharedPortGroup)
	mux.HandleFunc("POST /api/v1/network/vxlan/preview", s.previewVXLAN)
	mux.HandleFunc("POST /api/v1/network/vxlan/status", s.checkVXLAN)
	mux.HandleFunc("POST /api/v1/network/vxlan", s.submitVXLAN)
	mux.HandleFunc("POST /api/v1/network/vxlan/jobs/{id}/resume", s.resumeVXLAN)
	mux.HandleFunc("POST /api/v1/hosts/{id}/vms/{vm}/finish-installation", s.finishInstallation)
	mux.HandleFunc("POST /api/v1/hosts/{id}/isos", s.submitISOs)
	mux.HandleFunc("GET /api/v1/media/catalog", s.listOSCatalog)
	mux.HandleFunc("POST /api/v1/hosts/{id}/isos/catalog", s.submitCatalogISOs)
	mux.HandleFunc("POST /api/v1/hosts/{id}/isos/windows", s.submitWindowsISO)
	mux.HandleFunc("GET /api/v1/jobs", s.listJobs)
	mux.HandleFunc("GET /api/v1/jobs/running-count", s.runningJobCount)
	mux.HandleFunc("GET /api/v1/jobs/{id}", s.getJob)
	if s.notifications != nil {
		s.registerNotifications(mux)
	}
	return s.securityHeaders(mux)
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.webOrigin(r) {
			writeError(w, http.StatusForbidden, "invalid_origin", "The request origin does not match the platform.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type sessionResponse struct {
	OIDC             bool       `json:"oidc,omitempty"`
	InstallerAccount bool       `json:"installerAccount,omitempty"`
	SetupRequired    bool       `json:"setupRequired"`
	User             *auth.User `json:"user"`
	CSRFToken        string     `json:"csrfToken,omitempty"`
}

func (s *Server) getSession(w http.ResponseWriter, r *http.Request) {
	if token := s.sessionToken(r); token != "" {
		user, err := s.auth.CurrentUser(r.Context(), token)
		if err == nil {
			writeJSON(w, http.StatusOK, sessionResponse{User: &user, CSRFToken: s.auth.CSRFToken(token)})
			return
		}
		if !errors.Is(err, auth.ErrSession) {
			s.internalError(w, "read session", err)
			return
		}
	}
	setupRequired, err := s.auth.SetupRequired(r.Context())
	if err != nil {
		s.internalError(w, "check first-run setup", err)
		return
	}
	writeJSON(w, http.StatusOK, sessionResponse{OIDC: s.federated != nil && !setupRequired, SetupRequired: setupRequired, InstallerAccount: setupRequired && s.auth.UsesInstallerAccount()})
}

type authenticationInput struct {
	Email          string `json:"email"`
	Username       string `json:"username"`
	Password       string `json:"password"`
	BootstrapToken string `json:"bootstrapToken,omitempty"`
}

func (s *Server) readAuthentication(w http.ResponseWriter, r *http.Request) (authenticationInput, string, bool) {
	var input authenticationInput
	if !decodeBody(w, r, &input, 8192) {
		return input, "", false
	}
	if input.Email != "" && input.Username != "" {
		writeError(w, http.StatusBadRequest, "invalid_account", "Supply one login identifier.")
		return input, "", false
	}
	identifier := input.Username
	if identifier == "" {
		identifier = input.Email
	}
	return input, identifier, s.allowAuthentication(w, r, identifier)
}

func (s *Server) bootstrap(w http.ResponseWriter, r *http.Request) {
	input, identifier, ok := s.readAuthentication(w, r)
	if !ok {
		return
	}
	required, err := s.auth.SetupRequired(r.Context())
	if err != nil {
		s.internalError(w, "check first-run setup", err)
		return
	}
	if !required {
		writeError(w, http.StatusConflict, "setup_complete", "An administrator has already been created.")
		return
	}
	if input.BootstrapToken == "" {
		input.BootstrapToken = r.Header.Get("X-BBHyper-Setup-Token")
		if input.BootstrapToken == "" {
			writeError(w, http.StatusForbidden, "setup_local_network_required", "Open BBHyper directly over a private connection to create the first administrator.")
			return
		}
	}
	var initialize func(context.Context, pgx.Tx, auth.User) error
	if local := s.localAgent; local != nil {
		initialize = func(ctx context.Context, tx pgx.Tx, user auth.User) error {
			return s.inventory.RegisterLocal(ctx, tx, user, local.Token, local.Certificate)
		}
	}
	token, err := s.auth.Bootstrap(r.Context(), identifier, input.Password, input.BootstrapToken, initialize)
	if errors.Is(err, inventory.ErrLocalAgent) {
		s.log.Warn("first-run setup could not reach its node agent", "error", err.Error())
		writeError(w, http.StatusServiceUnavailable, "local_agent_unavailable", "The local BBHyper agent is not ready. Retry setup after the agent starts.")
		return
	}
	s.finishAuthentication(w, err, token)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	input, identifier, ok := s.readAuthentication(w, r)
	if !ok {
		return
	}
	token, err := s.auth.Login(r.Context(), identifier, input.Password)
	s.finishAuthentication(w, err, token)
}

func (s *Server) finishAuthentication(w http.ResponseWriter, err error, token string) {
	switch {
	case errors.Is(err, auth.ErrCredentials):
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "The credentials were rejected.")
	case errors.Is(err, auth.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid_account", "Use a valid username and a password of at least eight characters.")
	case errors.Is(err, auth.ErrSetupComplete):
		writeError(w, http.StatusConflict, "setup_complete", "An administrator has already been created.")
	case err != nil:
		s.internalError(w, "authenticate account", err)
	default:
		s.writeSessionCookie(w, token, int(auth.SessionLifetime.Seconds()))
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	user, ok := s.authorize(w, r, "")
	if !ok {
		return
	}
	if err := s.auth.Logout(r.Context(), user, s.sessionToken(r)); err != nil {
		s.internalError(w, "revoke session", err)
		return
	}
	s.writeSessionCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listFeatures(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorize(w, r, "features.read"); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.catalog)
}

func (s *Server) healthReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if s.db.Ping(ctx) != nil || s.redis.Ping(ctx).Err() != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not-ready"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request, permission string) (auth.User, bool) {
	return s.authorizeWithDenial(w, r, permission, nil)
}

func (s *Server) authorizeWithDenial(w http.ResponseWriter, r *http.Request, permission string, denied func(auth.User)) (auth.User, bool) {
	if len(r.Header.Values("Authorization")) != 0 {
		return s.authorizeAPIRead(w, r, permission)
	}
	token := s.sessionToken(r)
	user, err := s.auth.CurrentUser(r.Context(), token)
	if errors.Is(err, auth.ErrSession) {
		writeError(w, http.StatusUnauthorized, "authentication_required", "Sign in to continue.")
		return auth.User{}, false
	}
	if err != nil {
		s.internalError(w, "authorize request", err)
		return auth.User{}, false
	}
	if permission != "" && !user.Can(permission) {
		if denied != nil {
			denied(user)
		}
		writeError(w, http.StatusForbidden, "permission_denied", "The required permission is missing.")
		return auth.User{}, false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead &&
		!s.auth.VerifyCSRF(token, r.Header.Get("X-CSRF-Token")) {
		if denied != nil {
			denied(user)
		}
		writeError(w, http.StatusForbidden, "csrf_rejected", "Refresh the session and try again.")
		return auth.User{}, false
	}
	return user, true
}

var loginLimit = redis.NewScript(`
local count = redis.call('INCR', KEYS[1])
if count == 1 then
  redis.call('EXPIRE', KEYS[1], ARGV[1])
end
return count
`)

func (s *Server) allowAuthentication(w http.ResponseWriter, r *http.Request, identifier string) bool {
	address, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		address = r.RemoteAddr
	}
	sources := []struct {
		prefix string
		key    string
		max    int
	}{
		{"source", address, 60},
		{"account", strings.TrimSpace(strings.ToLower(identifier)), 10},
	}
	for _, source := range sources {
		key := fmt.Sprintf("bbhyper:auth:%s:%x", source.prefix, sha256.Sum256([]byte(source.key)))
		count, err := loginLimit.Run(r.Context(), s.redis, []string{key}, 60).Int()
		if err != nil {
			s.log.Error("authentication rate limiter unavailable")
			writeError(w, http.StatusServiceUnavailable, "authentication_unavailable", "Authentication is temporarily unavailable.")
			return false
		}
		if count > source.max {
			w.Header().Set("Retry-After", "60")
			writeError(w, http.StatusTooManyRequests, "rate_limited", "Too many authentication attempts. Try again shortly.")
			return false
		}
	}
	return true
}

func (s *Server) cookieName() string {
	if s.secure {
		return "__Host-bbhyper-session"
	}
	return "bbhyper-loopback-session"
}

func (s *Server) sessionToken(r *http.Request) string {
	cookie, err := r.Cookie(s.cookieName())
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (s *Server) writeSessionCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(), Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) internalError(w http.ResponseWriter, operation string, err error) {
	s.log.Error(operation, "error_type", fmt.Sprintf("%T", err))
	writeError(w, http.StatusInternalServerError, "internal_error", "The request could not be completed.")
}

func decodeBody(w http.ResponseWriter, r *http.Request, target any, maxBytes int64) bool {
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "json_required", "Send an application/json body.")
		return false
	}
	reader := http.MaxBytesReader(w, r.Body, maxBytes)
	defer reader.Close()
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body is invalid.")
		return false
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_json", "Send exactly one JSON object.")
		return false
	}
	return true
}

type errorResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorResponse{Code: code, Message: message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// The optional DNS origin must match both the provisioned name and this request.
// The management IP remains the origin for pinned node enrollment.
func (s *Server) webOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) != 1 {
		return false
	}
	if origins[0] == s.origin {
		return true
	}
	if !s.secure || origins[0] != "https://"+r.Host {
		return false
	}
	domain, err := os.ReadFile("/etc/bbhyper/acme-active")
	return err == nil && exactWebDomain(r.Host, string(domain))
}

func exactWebDomain(host, domain string) bool {
	domain = strings.TrimSpace(domain)
	if host != domain || !strings.Contains(domain, ".") || net.ParseIP(domain) != nil || len(domain) > 253 {
		return false
	}
	for _, label := range strings.Split(domain, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func (s *Server) crossCluster(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, "vms.power")
	if !ok {
		return
	}
	var input *jobs.CrossClusterInput
	if r.Method == http.MethodPost {
		input = new(jobs.CrossClusterInput)
		if !decodeBody(w, r, input, 2048) {
			return
		}
	}
	state, e := s.jobs.CrossCluster(r.Context(), actor, r.PathValue("id"), input)
	if e != nil {
		writeError(w, http.StatusConflict, "cross_cluster_rejected", "Check your administrator role, host bindings and active moves.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": r.PathValue("id"), "state": state})
}

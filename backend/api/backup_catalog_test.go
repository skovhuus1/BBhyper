package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/migrations"
	"virtualization-platform/network-engine"
)

func TestBackupCatalogOrganizationAccess(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_BACKUP_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := pgxpool.New(ctx, dsn)
	must(err)
	defer db.Close()
	must(migrations.Apply(ctx, db, log))
	var organization, otherOrganization string
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Backup catalog') RETURNING id::text").Scan(&organization))
	must(db.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Other backup catalog') RETURNING id::text").Scan(&otherOrganization))
	session := func(account auth.User) string {
		t.Helper()
		raw := make([]byte, 32)
		_, err := rand.Read(raw)
		must(err)
		digest := sha256.Sum256(raw)
		_, err = db.Exec(ctx, "INSERT INTO sessions (token_digest,user_id,expires_at) VALUES ($1,$2,$3)",
			digest[:], account.ID, time.Now().Add(time.Hour))
		must(err)
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	user := func(org, role string) (auth.User, string) {
		t.Helper()
		account := auth.User{OrganizationID: org, Email: compute.NewID() + "@example.test"}
		must(db.QueryRow(ctx, "INSERT INTO users (organization_id,email,password_hash) VALUES ($1,$2,'test') RETURNING id::text",
			org, account.Email).Scan(&account.ID))
		_, err := db.Exec(ctx, "INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id) VALUES ($1,$2,'organization',$3)", account.ID, role, org)
		must(err)
		return account, session(account)
	}
	owner, backupSession := user(organization, "backup-admin")
	secondBackupSession := session(owner)
	_, readOnlySession := user(organization, "read-only")
	_, otherSession := user(otherOrganization, "backup-admin")
	_, setupSession := user(organization, "super-admin")
	_, otherSetupSession := user(otherOrganization, "super-admin")

	key := bytes.Repeat([]byte{27}, 32)
	vault, err := secrets.New(key)
	must(err)
	authentication, err := auth.New(db, "", key, nil)
	must(err)
	agentID, repositoryID := compute.NewID(), compute.NewID()
	copyRepositoryID, sftpRepositoryID, nfsRepositoryID := compute.NewID(), compute.NewID(), compute.NewID()
	vmID, runningVMID := compute.NewID(), compute.NewID()
	vmRevision := strings.Repeat("d", 64)
	s3Connection := backup.S3ConnectionRequest{RepositoryID: compute.NewID(), Endpoint: "https://minio.example",
		Bucket: "bbh-fixture", Region: "us-east-1", S3Credentials: backup.S3Credentials{AccessKey: "fixture-access", SecretKey: "fixture-secret"}}
	s3Registration := backup.S3RegistrationRequest{S3ConnectionRequest: s3Connection, Name: "S3 fixture", RecoveryIdentity: "fixture-recovery-secret"}
	var setupConnections, setupRegistrations, recoveryScans, recoveryInspections atomic.Int32
	recoveryVMID := compute.NewID()
	recoveryAnalysis := compute.RecoveryDiskAnalysisRequest{VMID: recoveryVMID, Revision: strings.Repeat("a", 64)}
	downloadContent := []byte{0, 0xff, 0x7f, 0x85}
	downloadPath := filepath.Join(t.TempDir(), "recovered-file")
	must(os.WriteFile(downloadPath, downloadContent, 0600))
	downloadDigest := sha256.Sum256(downloadContent)
	var preparedDownload atomic.Pointer[compute.RecoveryDownload]
	pointID := compute.NewID()
	manifestDigest := strings.Repeat("a", 64)
	pointSource := backup.VerificationRequest{RepositoryID: repositoryID, PointID: pointID, ManifestSHA256: manifestDigest}
	offsiteFileSource := backup.VerificationRequest{RepositoryID: sftpRepositoryID, PointID: pointID, ManifestSHA256: manifestDigest, Offsite: true}
	offsitePreparationID := compute.NewID()
	var offsitePreparationCalls atomic.Int32
	dataDiskID := compute.NewID()
	diskRestoreStorageID := compute.NewID()
	localDataStore := backup.LocalBackupStorage{ID: diskRestoreStorageID, Name: "ci-usb", FreeBytes: 3 << 30, CapacityBytes: 4 << 30, ExternalDrive: true}
	var backupFileRequests atomic.Int32
	var mountRequest atomic.Pointer[compute.BackupMountOperation]
	retentionPlanID, retainedPoint := strings.Repeat("e", 64), compute.NewID()
	retentionJobID, protectionJobID, collectionJobID := compute.NewID(), compute.NewID(), compute.NewID()
	var resumeRetention atomic.Bool
	var retentionCalls atomic.Int32
	var verifyCalls atomic.Int32
	var createCalls atomic.Int32
	var resetTrackingCalls atomic.Int32
	resetDiskID := compute.NewID()
	var snapshotCalls atomic.Int32
	var snapshotRestoreCalls atomic.Int32
	var snapshotSourceStopped atomic.Bool
	var latestSnapshotGeneration atomic.Pointer[string]
	var latestSnapshotPlan atomic.Pointer[string]
	var restoreCalls atomic.Int32
	var diskRestoreCalls atomic.Int32
	var checkCalls atomic.Int32
	var copyCalls atomic.Int32
	var latestCreatedPoint atomic.Pointer[string]
	var failPlanVerification atomic.Bool
	var failPlanCopy atomic.Bool
	var failPlanCopyTarget atomic.Pointer[string]
	var pendingPlanCopyTarget atomic.Pointer[string]
	var planCheckTarget atomic.Pointer[string]
	isCreatedPoint := func(id string) bool {
		point := latestCreatedPoint.Load()
		return point != nil && id == *point
	}
	var restoredVM atomic.Pointer[agent.Resource]
	destinationGeneration := network.GroupRevision("builtin:1")
	token := base64.RawURLEncoding.EncodeToString(key)
	rawClient, privateKey, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	certificate := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	rawCertificate, err := x509.CreateCertificate(rand.Reader, certificate, certificate, rawClient, privateKey)
	must(err)
	identity := &tls.Certificate{Certificate: [][]byte{rawCertificate}, PrivateKey: privateKey}
	controller, err := agent.ServerTLS(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rawCertificate}))
	must(err)
	agentHandler, err := agent.Handler(token, agentID, func(context.Context) (agent.Snapshot, error) {
		snapshotSourceStatus := "running"
		if snapshotSourceStopped.Load() {
			snapshotSourceStatus = "stopped"
		}
		result := agent.Snapshot{Protocol: agent.ProtocolVersion, AgentID: agentID, Hostname: "backup-fixture", Version: "ci", Kernel: "6.12",
			Capabilities: agent.Capabilities{QEMU: agent.Runtime{Available: true}, VMCreate: true, VMBackup: true, VMRestore: true, VMBackupCheck: true, VMPower: true,
				VMRestoreNetworkMapping: true, VMRestoreDataStores: []backup.LocalBackupStorage{localDataStore},
				VMDiskImport: true, BackupDiskRestore: true, BackupDiskRestoreStorage: true, BackupDiskRestoreOffsite: true,
				BackupFileRecovery: true, BackupFileRecoveryOffsite: true, BackupMount: true,
				VMBackupCheckSchedule: true, VMBackupCopy: true, VMBackupRemoteCheck: true, VMGuestAgent: true, VMFilesystemSnapshots: true, VMSnapshotRestore: true, VMBackupRetention: true,
				PortGroups: []network.PortGroup{{VLAN: 1, Name: "Restore test network", Generation: destinationGeneration}}},
			Resources: []agent.Resource{
				{Kind: "host", ExternalID: agentID, Name: "Backup fixture", Node: "backup-fixture", Status: "online"},
				{Kind: "vm", ExternalID: vmID, Name: "Stopped backup source", Node: "backup-fixture", Status: "stopped", ConfigurationRevision: vmRevision},
				{Kind: "vm", ExternalID: runningVMID, Name: "Running VM", Node: "backup-fixture", Status: snapshotSourceStatus,
					ConfigurationRevision: vmRevision, GuestAgentEnabled: true, GuestFirmware: compute.GuestFirmware{Mode: compute.FirmwareUEFI, TPM2: true}},
			}}
		if restored := restoredVM.Load(); restored != nil {
			result.Resources = append(result.Resources, *restored)
		}
		return result, nil
	}, nil, nil, nil, nil, nil, nil, nil, agent.NativeOperations{
		ReadRecoveryDisks: func(_ context.Context, id string, _ struct{}) (compute.RecoveryDiskInventory, error) {
			if id != agentID {
				return compute.RecoveryDiskInventory{}, agent.VMError{Code: "invalid_recovery_disks"}
			}
			recoveryScans.Add(1)
			return compute.RecoveryDiskInventory{ZFSState: "unsupported", Disks: []compute.RecoveryDisk{
				{VMID: recoveryVMID, Name: "disk.qcow2", Format: "qcow2", SizeBytes: 1 << 30, Revision: recoveryAnalysis.Revision, Retired: true},
			}}, nil
		},
		InspectRecoveryDisk: func(_ context.Context, id string, input compute.RecoveryDiskAnalysisRequest) (compute.RecoveryDiskAnalysis, error) {
			recoveryInspections.Add(1)
			if id != agentID || input != recoveryAnalysis {
				return compute.RecoveryDiskAnalysis{}, agent.VMError{Code: "recovery_disk_analysis_changed"}
			}
			return compute.RecoveryDiskAnalysis{Source: input, Header: "standalone", Check: "consistent",
				Version: 3, VirtualBytes: 1 << 30}, nil
		},
		BrowseRecoveryDisk: func(_ context.Context, id string, query compute.RecoveryDiskFileQuery) (compute.RecoveryDiskFilePage, error) {
			if query.Backup != nil {
				backupFileRequests.Add(1)
				local := *query.Backup == pointSource && query.OffsiteStageID == ""
				offsite := *query.Backup == offsiteFileSource && query.OffsiteStageID == offsitePreparationID
				if id != agentID || (!local && !offsite) {
					return compute.RecoveryDiskFilePage{}, agent.VMError{Code: "backup_catalog_integrity"}
				}
				if query.BackupDiskID != "" && query.BackupDiskID != dataDiskID {
					return compute.RecoveryDiskFilePage{}, agent.VMError{Code: "backup_data_disk_missing"}
				}
			} else if id != agentID || query.Source != recoveryAnalysis {
				return compute.RecoveryDiskFilePage{}, agent.VMError{Code: "recovery_disk_analysis_changed"}
			}
			return compute.RecoveryDiskFilePage{Action: query.Action,
				Filesystems: []compute.BackupFilesystem{{Device: "/dev/sda1", Type: "ext4"}}}, nil
		},
		BackupMount: func(_ context.Context, id string, operation compute.BackupMountOperation) (compute.BackupMountStatus, error) {
			if id != agentID || !operation.Valid() {
				return compute.BackupMountStatus{}, agent.VMError{Code: "invalid_backup_mount"}
			}
			if operation.Action == "start" {
				mountRequest.Store(&operation)
			}
			started := mountRequest.Load()
			if started == nil || started.ID != operation.ID {
				return compute.BackupMountStatus{State: "idle"}, nil
			}
			if operation.Action == "stop" {
				mountRequest.Store(nil)
				return compute.BackupMountStatus{State: "stopping"}, nil
			}
			return compute.BackupMountStatus{State: "mounted", Mountpoint: "/run/bbhyper-backup-mount-" + operation.ID + "/disk",
				DiskID: started.Selection.DiskID, Device: started.Selection.Device}, nil
		},
		PrepareRecoveryDownload: func(_ context.Context, id string, input compute.RecoveryDownloadRequest) (compute.RecoveryDownload, error) {
			if source := input.Query.Backup; source != nil {
				backupFileRequests.Add(1)
				local := *source == pointSource && input.Query.OffsiteStageID == ""
				offsite := *source == offsiteFileSource && input.Query.OffsiteStageID == offsitePreparationID
				if id != agentID || (!local && !offsite) {
					return compute.RecoveryDownload{}, agent.VMError{Code: "backup_catalog_integrity"}
				}
				if input.Query.BackupDiskID != dataDiskID {
					return compute.RecoveryDownload{}, agent.VMError{Code: "backup_data_disk_missing"}
				}
			} else if id != agentID || input.Query.Source != recoveryAnalysis {
				return compute.RecoveryDownload{}, agent.VMError{Code: "recovery_disk_analysis_changed"}
			}
			result := compute.RecoveryDownload{ID: input.ID, Name: "bevis.bin",
				RecoveredFile: compute.RecoveredFile{Bytes: int64(len(downloadContent)), SHA256: fmt.Sprintf("%x", downloadDigest)}}
			preparedDownload.Store(&result)
			return result, nil
		},
		PrepareBackupFiles: func(_ context.Context, id string, input backup.VerificationRequest) (backup.FilePreparationStatus, error) {
			if id != offsitePreparationID || input != offsiteFileSource {
				return backup.FilePreparationStatus{State: "failed", ErrorCode: "backup_catalog_integrity"}, nil
			}
			if offsitePreparationCalls.Add(1) == 1 {
				return backup.FilePreparationStatus{State: "pending"}, nil
			}
			now := time.Now().UTC()
			return backup.FilePreparationStatus{State: "completed", Receipt: &backup.FilePreparationReceipt{
				VerificationRequest: input, ID: id, PreparedAt: now, ExpiresAt: now.Add(backup.FilePreparationLifetime),
				Disks: backup.VerifiedBackupDisks{SystemBytes: 512, DataDisks: []backup.PointDataDisk{{ID: dataDiskID, Slot: 2, SizeGiB: 2}}},
			}}, nil
		},
		OpenRecoveryDownload: func(id string) (*os.File, compute.RecoveryDownload, error) {
			result := preparedDownload.Load()
			if result == nil || result.ID != id {
				return nil, compute.RecoveryDownload{}, os.ErrNotExist
			}
			file, err := os.Open(downloadPath)
			return file, *result, err
		},
		TestS3Connection: func(_ context.Context, id string, input backup.S3ConnectionRequest) (backup.S3RepositoryCheck, error) {
			if id != agentID || input != s3Connection {
				return backup.S3RepositoryCheck{}, agent.VMError{Code: "backup_s3_connection_failed"}
			}
			setupConnections.Add(1)
			return backup.S3RepositoryCheck{Ready: true, ProbeCleaned: true}, nil
		},
		RegisterS3Repository: func(_ context.Context, id string, input backup.S3RegistrationRequest) (backup.S3RepositoryCheck, error) {
			if id != agentID || input != s3Registration {
				return backup.S3RepositoryCheck{}, agent.VMError{Code: "backup_s3_registration_failed"}
			}
			setupRegistrations.Add(1)
			return backup.S3RepositoryCheck{Ready: true, ProbeCleaned: true}, nil
		},
		ResetVMBackupTracking: func(_ context.Context, id string, input compute.BackupTrackingReset) (compute.BackupTrackingReport, error) {
			resetTrackingCalls.Add(1)
			if id != vmID {
				return compute.BackupTrackingReport{}, agent.VMError{Code: "vm_not_found"}
			}
			if input.Revision != vmRevision {
				return compute.BackupTrackingReport{}, agent.VMError{Code: "vm_backup_tracking_changed"}
			}
			if input.DiskID != "" {
				if input.DiskID != resetDiskID {
					return compute.BackupTrackingReport{}, agent.VMError{Code: "vm_backup_tracking_changed"}
				}
				return compute.BackupTrackingReport{VMID: vmID, State: compute.BackupTrackingActive,
					ConfigurationRevision: vmRevision, ResetRevision: vmRevision,
					DataDisks: []compute.DataDiskBackupTracking{{DiskID: resetDiskID, State: compute.BackupTrackingUnconfigured}}}, nil
			}
			return compute.BackupTrackingReport{VMID: vmID, State: compute.BackupTrackingUnconfigured}, nil
		},
		FilesystemSnapshot: func(_ context.Context, id string, input compute.FilesystemSnapshotRequest) (compute.FilesystemSnapshotStatus, error) {
			if input.VMID != runningVMID || input.Revision != vmRevision || input.Keep != 3 {
				t.Errorf("unexpected scheduled snapshot: %+v", input)
				return compute.FilesystemSnapshotStatus{State: "failed", ErrorCode: "vm_revision_changed"}, nil
			}
			if snapshotCalls.Add(1) == 1 {
				return compute.FilesystemSnapshotStatus{State: "pending"}, nil
			}
			latestSnapshotGeneration.Store(&id)
			latestSnapshotPlan.Store(&input.PlanID)
			return compute.FilesystemSnapshotStatus{State: "completed", Receipt: &compute.FilesystemSnapshotReceipt{
				FilesystemSnapshotRequest: input, OperationID: id, Snapshot: "bbh-" + id,
			}}, nil
		},
		SnapshotCatalog: func(_ context.Context, id string, query compute.FilesystemSnapshotCatalogQuery) (compute.FilesystemSnapshotCatalog, error) {
			generation, plan := latestSnapshotGeneration.Load(), latestSnapshotPlan.Load()
			if generation == nil || plan == nil || id != runningVMID || query.VMID != runningVMID || query.PlanID != *plan {
				t.Errorf("unexpected snapshot catalog query: %s %+v", id, query)
				return compute.FilesystemSnapshotCatalog{}, errors.New("unexpected plan or source")
			}
			state := "running"
			if snapshotSourceStopped.Load() {
				state = "stopped"
			}
			return compute.FilesystemSnapshotCatalog{FilesystemSnapshotCatalogQuery: query, SourceRevision: vmRevision, SourceState: state,
				RestoreCapable: true, Generations: []string{compute.NewID(), *generation}}, nil
		},
		SnapshotRestore: func(_ context.Context, id string, input compute.FilesystemSnapshotRestoreRequest) (compute.FilesystemSnapshotRestoreStatus, error) {
			generation := latestSnapshotGeneration.Load()
			if generation == nil || id != input.VMID || input.SourceVMID != runningVMID || input.GenerationID != *generation ||
				input.SourceRevision != vmRevision || input.Name != "Snapshot restore fixture" || !snapshotSourceStopped.Load() {
				t.Errorf("unexpected snapshot restore: %+v", input)
			}
			switch snapshotRestoreCalls.Add(1) {
			case 1:
				return compute.FilesystemSnapshotRestoreStatus{}, errors.New("test agent response interrupted")
			case 2:
				percent := 42
				return compute.FilesystemSnapshotRestoreStatus{State: "pending", Progress: &compute.SnapshotRestoreProgress{Stage: "copy", Percent: &percent}}, nil
			default:
				return compute.FilesystemSnapshotRestoreStatus{State: "completed", Receipt: &compute.FilesystemSnapshotRestoreReceipt{
					FilesystemSnapshotRestoreRequest: input, VirtualBytes: 1 << 30,
				}}, nil
			}
		},
		CheckBackup: func(_ context.Context, id string, input backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error) {
			repository := repositoryID
			if isCreatedPoint(input.PointID) {
				repository = copyRepositoryID
				if selected := planCheckTarget.Load(); selected != nil {
					repository = *selected
				}
			}
			if input.RepositoryID != repository || (input.PointID != pointID && !isCreatedPoint(input.PointID)) || input.ManifestSHA256 != manifestDigest ||
				input.TimeoutSeconds != 30 || input.Application != "/bin/check-app" || len(input.Arguments) != 1 {
				return backup.RestoreCheckStatus{State: "failed", ErrorCode: "backup_catalog_integrity"}, nil
			}
			if checkCalls.Add(1) == 1 {
				return backup.RestoreCheckStatus{State: "pending"}, nil
			}
			now := time.Now().UTC()
			report := &backup.RestoreReport{ID: id, TestVMID: compute.NewID(), RecoveryPointID: input.PointID, ManifestSHA256: manifestDigest,
				StartedAt: now, FinishedAt: now, BackupCompleted: true, IntegrityVerified: true, BootVerified: true,
				GuestAgentVerified: true, RestoreTested: true, CleanupCompleted: true, ApplicationHealthStatus: "passed"}
			if input.Arguments[0] == "fail" {
				report.ApplicationHealthStatus, report.ErrorCode = "failed", "backup_check_application_failed"
				return backup.RestoreCheckStatus{State: "failed", Report: report, ErrorCode: report.ErrorCode}, nil
			}
			return backup.RestoreCheckStatus{State: "completed", Report: report}, nil
		},
		CopyBackup: func(_ context.Context, _ string, input backup.CopyRequest) (backup.CopyStatus, error) {
			created := isCreatedPoint(input.PointID)
			destinationAllowed := input.DestinationRepositoryID == copyRepositoryID ||
				(created && (input.DestinationRepositoryID == sftpRepositoryID || input.DestinationRepositoryID == nfsRepositoryID))
			if input.RepositoryID != repositoryID || !destinationAllowed ||
				(input.PointID != pointID && !created) || input.ManifestSHA256 != manifestDigest {
				return backup.CopyStatus{State: "failed", ErrorCode: "backup_catalog_integrity"}, nil
			}
			if copyCalls.Add(1) == 1 {
				return backup.CopyStatus{State: "pending"}, nil
			}
			pending := pendingPlanCopyTarget.Load()
			if created && pending != nil && *pending == input.DestinationRepositoryID {
				return backup.CopyStatus{State: "pending"}, nil
			}
			failed := failPlanCopyTarget.Load()
			if created && (failPlanCopy.Load() || (failed != nil && *failed == input.DestinationRepositoryID)) {
				return backup.CopyStatus{State: "failed", ErrorCode: "backup_copy_failed"}, nil
			}
			return backup.CopyStatus{State: "completed", Receipt: &backup.CopyReceipt{
				CopyRequest: input, Files: 2, StoredBytes: 512, CopiedAt: time.Now().UTC(),
			}}, nil
		},
		RestoreBackup: func(_ context.Context, id string, input backup.RestoreRequest) (backup.RestoreStatus, error) {
			if input.RepositoryID != repositoryID || input.PointID != pointID || input.ManifestSHA256 != manifestDigest {
				return backup.RestoreStatus{State: "failed", ErrorCode: "backup_catalog_integrity"}, nil
			}
			if restoreCalls.Add(1) == 1 {
				return backup.RestoreStatus{State: "pending"}, nil
			}
			restoredVM.Store(&agent.Resource{Kind: "vm", ExternalID: id, Name: input.Name, Node: "backup-fixture", Status: "stopped",
				NetworkVLAN: input.NetworkVLAN, NetworkGeneration: input.NetworkGeneration, ConfigurationRevision: vmRevision})
			return backup.RestoreStatus{State: "completed", Receipt: &backup.RestoreReceipt{
				RestoreRequest: input, VMID: id, VMName: input.Name, RestoredAt: time.Now().UTC(), VirtualBytes: 512,
			}}, nil
		},
		RestoreBackupDisk: func(_ context.Context, id string, input backup.DiskRestoreRequest) (backup.DiskRestoreStatus, error) {
			if input.Offsite && input.RepositoryID == sftpRepositoryID && input.PointID == pointID && input.ManifestSHA256 == manifestDigest &&
				input.DiskID == dataDiskID && input.StorageID == "" {
				return backup.DiskRestoreStatus{State: "completed", Receipt: &backup.DiskRestoreReceipt{
					DiskRestoreRequest: input, DiskName: backup.RestoredDiskName(id), RestoredAt: time.Now().UTC(), VirtualBytes: 2 << 30,
				}}, nil
			}
			if input.RepositoryID != repositoryID || input.PointID != pointID || input.ManifestSHA256 != manifestDigest {
				return backup.DiskRestoreStatus{State: "failed", ErrorCode: "backup_catalog_integrity"}, nil
			}
			if input.DiskID != dataDiskID {
				return backup.DiskRestoreStatus{State: "failed", ErrorCode: "backup_data_disk_missing"}, nil
			}
			if input.StorageID != diskRestoreStorageID {
				return backup.DiskRestoreStatus{State: "failed", ErrorCode: "backup_disk_restore_storage_unavailable"}, nil
			}
			if diskRestoreCalls.Add(1) == 1 {
				return backup.DiskRestoreStatus{State: "pending"}, nil
			}
			return backup.DiskRestoreStatus{State: "completed", Receipt: &backup.DiskRestoreReceipt{
				DiskRestoreRequest: input, DiskName: backup.RestoredDiskName(id), RestoredAt: time.Now().UTC(), VirtualBytes: 2 << 30,
				StorageName: "ci-usb", Directory: "/mnt/bbhyper-backup-volumes/ci-usb/" + backup.DiskRestoreDirectory,
			}}, nil
		},
		ListLocalBackupStorage: func(context.Context, string, struct{}) ([]backup.LocalBackupStorage, error) {
			return []backup.LocalBackupStorage{localDataStore}, nil
		},
		CreateBackup: func(_ context.Context, id string, input backup.CreationRequest) (backup.CreationStatus, error) {
			if input.RepositoryID != repositoryID || input.VMID != vmID || input.Revision != vmRevision {
				return backup.CreationStatus{State: "failed", ErrorCode: "vm_revision_changed"}, nil
			}
			if createCalls.Add(1) == 1 {
				return backup.CreationStatus{State: "pending"}, nil
			}
			latestCreatedPoint.Store(&id)
			return backup.CreationStatus{State: "completed", Receipt: &backup.CreationReceipt{
				CreationRequest: input, PointID: id, CreatedAt: time.Now().UTC(), ManifestSHA256: manifestDigest,
				VirtualBytes: 512, StoredBytes: 4096,
			}}, nil
		},
		VerifyBackup: func(_ context.Context, _ string, query backup.VerificationRequest) (backup.VerificationStatus, error) {
			created := isCreatedPoint(query.PointID)
			expectedRepository := repositoryID
			if query.Offsite {
				expectedRepository = sftpRepositoryID
			}
			if query.RepositoryID != expectedRepository || (query.PointID != pointID && !created) || query.ManifestSHA256 != manifestDigest ||
				(created && failPlanVerification.Load()) {
				return backup.VerificationStatus{State: "failed", ErrorCode: "backup_catalog_integrity"}, nil
			}
			if verifyCalls.Add(1) == 1 {
				return backup.VerificationStatus{State: "pending"}, nil
			}
			return backup.VerificationStatus{State: "completed", Receipt: &backup.VerificationReceipt{
				VerificationRequest: query, VerifiedAt: time.Now().UTC(), Files: 2,
			}}, nil
		},
		PreviewBackupRetention: func(_ context.Context, id string, query backup.RetentionPreviewQuery) (backup.RetentionPreviewPage, error) {
			if id != agentID || query.RepositoryID != repositoryID || query.Policy.VMID != vmID || query.Policy.KeepLast != 1 {
				return backup.RetentionPreviewPage{}, agent.VMError{Code: "backup_repository_unavailable"}
			}
			if query.ExpectedPlanID != "" && query.ExpectedPlanID != retentionPlanID {
				return backup.RetentionPreviewPage{}, agent.VMError{Code: "backup_retention_changed"}
			}
			return backup.RetentionPreviewPage{PlanID: retentionPlanID, AsOf: query.AsOf, PointCount: 2, ExpireCount: 1,
				Points: []backup.RetentionPoint{
					{ID: retainedPoint, VMID: vmID, ManifestSHA256: manifestDigest, CreatedAt: query.AsOf.Add(-time.Hour), Keep: true},
					{ID: pointID, VMID: vmID, ManifestSHA256: manifestDigest, CreatedAt: query.AsOf.Add(-2 * time.Hour)},
				}}, nil
		},
		RunBackupRetention: func(_ context.Context, id string, input backup.RetentionRequest) (backup.RetentionStatus, error) {
			receipt := backup.RetentionReceipt{RepositoryID: input.RepositoryID, Operation: input.Operation}
			if input.RepositoryID != repositoryID {
				return backup.RetentionStatus{State: "failed", ErrorCode: "backup_repository_unavailable"}, nil
			}
			switch input.Operation {
			case backup.RetentionApply:
				if id != retentionJobID || input.Run.PlanID != retentionPlanID || input.Run.Policy.VMID != vmID {
					return backup.RetentionStatus{State: "failed", ErrorCode: "backup_retention_changed"}, nil
				}
				retentionCalls.Add(1)
				if !resumeRetention.Load() {
					return backup.RetentionStatus{State: "pending"}, nil
				}
				receipt.PlanID, receipt.ExpiredCount = input.Run.PlanID, 1
			case backup.RetentionProtect:
				if id != protectionJobID || input.Change.PointID != retainedPoint || !input.Change.Protection.ManualHold {
					return backup.RetentionStatus{State: "failed", ErrorCode: "backup_retention_changed"}, nil
				}
				receipt.Protection = &input.Change.Protection
			case backup.RetentionCollect:
				if id != collectionJobID {
					return backup.RetentionStatus{State: "failed", ErrorCode: "backup_retention_changed"}, nil
				}
				receipt.Collection = &backup.GarbageCollectionResult{RemovedChunks: 1, RemovedStoredBytes: 512}
			}
			return backup.RetentionStatus{State: "completed", Receipt: &receipt}, nil
		},
		BackupCatalog: func(_ context.Context, _ string, query backup.CatalogQuery) (backup.Catalog, error) {
			if query.RepositoryID == "" {
				return backup.Catalog{Repositories: []backup.RepositorySummary{
					{ID: repositoryID, Name: "Local repository"},
					{ID: copyRepositoryID, Name: "SMB copy", Kind: "smb", FormatVersion: backup.Version, Available: true},
					{ID: sftpRepositoryID, Name: "SFTP copy", Kind: "sftp", FormatVersion: backup.Version, Available: true},
					{ID: nfsRepositoryID, Name: "NFS copy", Kind: "nfs", FormatVersion: backup.Version, Available: true},
				}}, nil
			}
			if query.RepositoryID == copyRepositoryID && query.Offset == 25 && query.Limit == 25 {
				return backup.Catalog{RepositoryID: copyRepositoryID, Points: []backup.PointSummary{}}, nil
			}
			if query.RepositoryID == repositoryID && query.Offset == 25 && query.Limit == 25 {
				return backup.Catalog{RepositoryID: repositoryID, Points: []backup.PointSummary{}}, nil
			}
			if query == (backup.CatalogQuery{RepositoryID: repositoryID, VMID: vmID, Limit: 1}) {
				now := time.Now().UTC()
				return backup.Catalog{RepositoryID: repositoryID, Points: []backup.PointSummary{
					{ID: pointID, VMID: vmID, VMName: "Stopped backup source", CreatedAt: &now,
						VirtualBytes: 512, ManifestSHA256: manifestDigest, Readable: true},
				}}, nil
			}
			return backup.Catalog{}, agent.VMError{Code: "backup_catalog_missing"}
		},
	})
	must(err)
	node := httptest.NewUnstartedServer(agentHandler)
	node.TLS = controller
	node.StartTLS()
	defer node.Close()
	inventoryService := inventory.New(db, vault, identity, time.Minute)
	host, err := inventoryService.Register(ctx, owner, inventory.RegisterInput{Name: "Backup host", Datacenter: "Lab",
		Endpoint: node.URL, Token: token, TLS: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: node.Certificate().Raw}))})
	must(err)
	jobService := jobs.New(db, vault, nil, nil, nil, nil, nil, nil, jobs.NativeWorkerOperations{
		VerifyBackup: inventoryService.VerifyBackup, CreateBackup: inventoryService.CreateBackup, RestoreBackup: inventoryService.RestoreBackup,
		RestoreBackupDisk:  inventoryService.RestoreBackupDisk,
		PrepareBackupFiles: inventoryService.PrepareBackupFiles,
		RetainBackups:      inventoryService.RunBackupRetention,
		CheckBackup:        inventoryService.CheckBackup,
		CopyBackup:         inventoryService.CopyBackup,
		FilesystemSnapshot: inventoryService.FilesystemSnapshot,
		SnapshotRestore:    inventoryService.RestoreFilesystemSnapshot,
		SnapshotCatalog:    inventoryService.FilesystemSnapshotCatalog,
	})
	s := &Server{db: db, auth: authentication, log: log, inventory: inventoryService, jobs: jobService, origin: "https://backup.test"}
	if address := os.Getenv("BBHYPER_TEST_RECOVERY_REDIS"); address != "" {
		s.redis = redis.NewClient(&redis.Options{Addr: address})
		t.Cleanup(func() { _ = s.redis.Close() })
		must(s.redis.Ping(ctx).Err())
	}
	handler := s.Handler()
	read := func(path, token string, status int) []byte {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			request.AddCookie(&http.Cookie{Name: s.cookieName(), Value: token})
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("GET %s returned %d, want %d: %s", path, response.Code, status, response.Body)
		}
		return response.Body.Bytes()
	}
	recoveryURL := "/api/v1/hosts/" + host + "/storage/recovery-disks"
	read(recoveryURL, "", http.StatusUnauthorized)
	read(recoveryURL, readOnlySession, http.StatusForbidden)
	read(recoveryURL, otherSession, http.StatusNotFound)
	var recovery compute.RecoveryDiskInventory
	must(json.Unmarshal(read(recoveryURL, backupSession, http.StatusOK), &recovery))
	if !recovery.Valid() || len(recovery.Disks) != 1 || recovery.Disks[0].VMID != recoveryVMID || recoveryScans.Load() != 1 {
		t.Fatalf("recovery disk inventory was unscoped or invalid: %+v, calls=%d", recovery, recoveryScans.Load())
	}

	catalogURL := "/api/v1/hosts/" + host + "/backup-repositories"
	read(catalogURL, "", http.StatusUnauthorized)
	read(catalogURL, readOnlySession, http.StatusForbidden)
	read(catalogURL, otherSession, http.StatusNotFound)
	var hosts []inventory.BackupHost
	must(json.Unmarshal(read("/api/v1/backup-hosts", otherSession, http.StatusOK), &hosts))
	if len(hosts) != 0 {
		t.Fatalf("another organization saw backup hosts: %+v", hosts)
	}
	must(json.Unmarshal(read("/api/v1/backup-hosts", backupSession, http.StatusOK), &hosts))
	if len(hosts) != 1 || hosts[0].ID != host || !hosts[0].RestoreCheckAvailable || !hosts[0].RestoreCheckScheduleAvailable ||
		!hosts[0].CopyAvailable || !hosts[0].RemoteRestoreCheckAvailable || !hosts[0].SnapshotsAvailable || !hosts[0].RetentionAvailable ||
		!hosts[0].FileRecoveryAvailable || !hosts[0].OffsiteFileRecoveryAvailable || !hosts[0].MountAvailable {
		t.Fatalf("backup admin could not find the enrolled host: %+v", hosts)
	}
	var catalog backup.Catalog
	must(json.Unmarshal(read(catalogURL, backupSession, http.StatusOK), &catalog))
	if len(catalog.Repositories) != 4 || catalog.Repositories[0].ID != repositoryID ||
		catalog.Repositories[1].ID != copyRepositoryID || catalog.Repositories[1].Kind != "smb" ||
		catalog.Repositories[2].ID != sftpRepositoryID || catalog.Repositories[2].Kind != "sftp" ||
		catalog.Repositories[3].ID != nfsRepositoryID || catalog.Repositories[3].Kind != "nfs" {
		t.Fatalf("backup admin could not read the node catalog: %+v", catalog)
	}
	read(catalogURL+"/"+repositoryID+"/points?offset=25", backupSession, http.StatusOK)
	read(catalogURL+"/"+repositoryID+"/points?offset=-1", backupSession, http.StatusBadRequest)

	verificationURL := catalogURL + "/" + repositoryID + "/points/" + pointID + "/verifications"
	jobID := compute.NewID()
	mutate := func(method, path, token string, input any, withCSRF bool, status int) []byte {
		t.Helper()
		payload, err := json.Marshal(input)
		must(err)
		request := httptest.NewRequest(method, path, bytes.NewReader(payload))
		request.AddCookie(&http.Cookie{Name: s.cookieName(), Value: token})
		request.Header.Set("Origin", s.origin)
		request.Header.Set("Content-Type", "application/json")
		if withCSRF {
			request.Header.Set("X-CSRF-Token", authentication.CSRFToken(token))
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, response.Code, status, response.Body)
		}
		return response.Body.Bytes()
	}
	postPath := func(path, token string, input any, withCSRF bool, status int) {
		t.Helper()
		mutate(http.MethodPost, path, token, input, withCSRF, status)
	}
	t.Run("self service with pinned media and concurrent quota", func(t *testing.T) {
		member, login := user(organization, "read-only")
		const path = "/api/v1/self-service"
		adminPath := path + "/" + member.ID
		size := jobs.VMQuota{CPU: 2, Memory: 2048, Disk: 20}
		tpl := jobs.ApprovedVM{ID: compute.NewID(), Host: host, Title: "Lab Linux", VMQuota: size,
			Image: compute.ExternalISO{Store: "library", Path: "Lab.iso", Revision: manifestDigest}, VLAN: 1, Generation: destinationGeneration}
		approval := jobs.Approval{Quota: size, Templates: []jobs.ApprovedVM{tpl}}
		mutate("PUT", adminPath, login, approval, true, 403)
		mutate("PUT", adminPath, setupSession, approval, true, 200)
		mutate("PUT", adminPath, setupSession, approval, true, 409)
		var profile jobs.SelfServiceProfile
		must(json.Unmarshal(read(path, login, 200), &profile))
		if profile.Revision == "" || len(profile.Templates) != 1 || profile.Templates[0] != tpl {
			t.Fatal("incorrect approved template")
		}
		input := jobs.SelfServiceRequest{ID: compute.NewID(), Revision: profile.Revision, Template: tpl.ID, Name: "Lab 1"}
		postPath(path, login, input, false, 403)
		postPath(path, otherSession, input, true, 403)
		postPath("/api/v1/hosts/"+host+"/vms", login, input, true, 403)
		for _, field := range []string{"networkVlan", "image", "vcpus", "hostId"} {
			postPath(path, login, map[string]any{"id": input.ID, "templateId": tpl.ID, "name": input.Name, "revision": input.Revision, field: "override"}, true, 400)
		}
		changed := input
		changed.Template = compute.NewID()
		postPath(path, login, changed, true, 403)
		replies := make(chan jobs.SelfServiceRequest, 2)
		statuses := make(chan int, 2)
		for range 2 {
			req := input
			req.ID = compute.NewID()
			raw, e := json.Marshal(req)
			must(e)
			request := httptest.NewRequest("POST", path, bytes.NewReader(raw))
			request.AddCookie(&http.Cookie{Name: s.cookieName(), Value: login})
			request.Header.Set("Origin", s.origin)
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("X-CSRF-Token", authentication.CSRFToken(login))
			go func() {
				res := httptest.NewRecorder()
				handler.ServeHTTP(res, request)
				if res.Code == 202 {
					replies <- req
				}
				statuses <- res.Code
			}()
		}
		a, b := <-statuses, <-statuses
		if min(a, b) != 202 || max(a, b) != 409 {
			t.Fatalf("concurrent quota statuses %d %d", a, b)
		}
		accepted := <-replies
		postPath(path, login, accepted, true, 202)
		mutate("GET", "/api/v1/hosts/"+host+"/vms/"+accepted.ID+"/serial-console", login, nil, false, 403)
		var saved agent.VMRequest
		must(db.QueryRow(ctx, "SELECT request FROM jobs WHERE id=$1 AND actor_id=$2 AND kind='vm.create'", accepted.ID, member.ID).Scan(&saved))
		if saved.ExternalISO != tpl.Image || saved.NetworkGeneration != tpl.Generation || saved.NetworkVLAN != 1 || saved.VCPUs != 2 || saved.MemoryMiB != 2048 || saved.DiskGiB != 20 {
			t.Fatal("unapproved configuration")
		}
		must(json.Unmarshal(read(path, login, 200), &profile))
		if profile.Used != size || len(profile.VMs) != 1 {
			t.Fatal("wrong resource reservation")
		}
		approval.Revision = profile.Revision
		approval.Templates = []jobs.ApprovedVM{}
		mutate("PUT", adminPath, setupSession, approval, true, 200)
		postPath(path, login, input, true, 403)
		// The isolated test has no VM worker. Avoid handing this fixture to other tests.
		_, err := db.Exec(ctx, "UPDATE jobs SET status='failed',finished_at=now(),error_code='vm_start_failed', attempts=1 WHERE id=$1", accepted.ID)
		must(err)
		for _, test := range []struct {
			code     string
			attempts int
			used     jobs.VMQuota
		}{
			{"vm_start_failed", 1, size}, {"vm_iso_changed", 2, size}, {"vm_iso_changed", 1, jobs.VMQuota{}},
		} {
			_, err = db.Exec(ctx, "UPDATE jobs SET error_code=$2, attempts=$3 WHERE id=$1", accepted.ID, test.code, test.attempts)
			must(err)
			must(json.Unmarshal(read(path, login, 200), &profile))
			if profile.Used != test.used || len(profile.VMs) != 1 || profile.VMs[0].Status != "failed" {
				t.Fatalf("incorrect quota after %#v", test)
			}
		}
	})
	analysisURL := "/api/v1/hosts/" + host + "/storage/recovery-disk-analysis"
	postPath(analysisURL, backupSession, recoveryAnalysis, false, http.StatusForbidden)
	postPath(analysisURL, readOnlySession, recoveryAnalysis, true, http.StatusForbidden)
	postPath(analysisURL, otherSession, recoveryAnalysis, true, http.StatusNotFound)
	if recoveryInspections.Load() != 0 {
		t.Fatal("an unauthorized disk inspection reached the node")
	}
	stale := recoveryAnalysis
	stale.Revision = strings.Repeat("b", 64)
	postPath(analysisURL, backupSession, stale, true, http.StatusConflict)
	var report compute.RecoveryDiskAnalysis
	must(json.Unmarshal(mutate(http.MethodPost, analysisURL, backupSession, recoveryAnalysis, true, http.StatusOK), &report))
	if recoveryInspections.Load() != 2 || !report.ValidFor(recoveryAnalysis) || report.Check != "consistent" {
		t.Fatalf("the node inspection was not delivered by mTLS: %+v", report)
	}
	browseURL := "/api/v1/hosts/" + host + "/storage/recovery-disk-files"
	browse := compute.RecoveryDiskFileQuery{Source: recoveryAnalysis, Action: "filesystems"}
	postPath(browseURL, backupSession, browse, false, http.StatusForbidden)
	postPath(browseURL, readOnlySession, browse, true, http.StatusForbidden)
	postPath(browseURL, otherSession, browse, true, http.StatusNotFound)
	postPath(browseURL, backupSession, compute.RecoveryDiskFileQuery{Source: recoveryAnalysis, Action: "directory",
		Device: "/dev/sda1", PathBase64: base64.StdEncoding.EncodeToString([]byte("/../escape"))}, true, http.StatusBadRequest)
	postPath(browseURL, backupSession, compute.RecoveryDiskFileQuery{Source: stale, Action: "filesystems"}, true, http.StatusConflict)
	var filePage compute.RecoveryDiskFilePage
	must(json.Unmarshal(mutate(http.MethodPost, browseURL, backupSession, browse, true, http.StatusOK), &filePage))
	if !filePage.ValidFor(browse) || len(filePage.Filesystems) != 1 || filePage.Filesystems[0].Device != "/dev/sda1" {
		t.Fatalf("the node file browser was not delivered by mTLS: %+v", filePage)
	}
	backupFilePath := catalogURL + "/" + repositoryID + "/points/" + pointID
	backupBrowseURL := backupFilePath + "/files"
	backupExportURL := backupFilePath + "/file-export"
	mountURL := backupFilePath + "/mount"
	startMount := map[string]string{"action": "start", "manifestSha256": manifestDigest, "diskId": dataDiskID, "device": "/dev/sda1"}
	mountStatus := map[string]string{"action": "status"}
	stopMount := map[string]string{"action": "stop"}
	postPath(mountURL, backupSession, startMount, false, http.StatusForbidden)
	postPath(mountURL, readOnlySession, startMount, true, http.StatusForbidden)
	postPath(mountURL, otherSession, startMount, true, http.StatusNotFound)
	postPath(mountURL, backupSession, map[string]string{"action": "start", "manifestSha256": manifestDigest, "device": "/dev/sda1:/:rw"}, true, http.StatusBadRequest)
	if mountRequest.Load() != nil {
		t.Fatal("an invalid or unauthorized mount reached the agent")
	}
	postPath(mountURL, backupSession, startMount, true, http.StatusOK)
	started := mountRequest.Load()
	if started == nil || started.ID != compute.BackupMountSessionID(organization, owner.ID, host, repositoryID, pointID) ||
		started.Selection.Source != pointSource || started.Selection.DiskID != dataDiskID {
		t.Fatalf("the agent did not receive the authenticated mount scope and disk: %+v", started)
	}
	var mountResult compute.BackupMountStatus
	must(json.Unmarshal(mutate(http.MethodPost, mountURL, setupSession, stopMount, true, http.StatusOK), &mountResult))
	if mountResult.State != "idle" || mountRequest.Load() == nil {
		t.Fatal("another user altered the active mount")
	}
	must(json.Unmarshal(mutate(http.MethodPost, mountURL, secondBackupSession, mountStatus, true, http.StatusOK), &mountResult))
	if mountResult.State != "mounted" || !mountResult.Valid(started.ID) {
		t.Fatalf("a new login could not locate its active mount: %+v", mountResult)
	}
	postPath(mountURL, backupSession, stopMount, true, http.StatusOK)
	var mountAudits int
	must(db.QueryRow(ctx, `SELECT count(DISTINCT action) FROM audit_logs
		WHERE organization_id=$1 AND actor_id=$2 AND subject_id=$3 AND result='requested'
		AND action IN ('backup.mount.start','backup.mount.stop')`, organization, owner.ID, pointID).Scan(&mountAudits))
	if mountAudits != 2 {
		t.Fatal("management did not audit both mount actions")
	}
	browsePoint := map[string]string{"manifestSha256": manifestDigest, "action": "filesystems", "diskId": dataDiskID}
	postPath(backupBrowseURL, backupSession, browsePoint, false, http.StatusForbidden)
	postPath(backupBrowseURL, readOnlySession, browsePoint, true, http.StatusForbidden)
	postPath(backupBrowseURL, otherSession, browsePoint, true, http.StatusNotFound)
	postPath(backupBrowseURL, backupSession, map[string]string{"action": "filesystems"}, true, http.StatusBadRequest)
	postPath(backupBrowseURL, backupSession, map[string]string{"manifestSha256": manifestDigest, "action": "filesystems", "diskId": "../data.qcow2"},
		true, http.StatusBadRequest)
	postPath(browseURL, backupSession, compute.RecoveryDiskFileQuery{Backup: &pointSource, Action: "filesystems"}, true, http.StatusBadRequest)
	if backupFileRequests.Load() != 0 {
		t.Fatal("an invalid or unauthorized backup file request reached the host")
	}
	postPath(backupBrowseURL, backupSession, map[string]string{"manifestSha256": stale.Revision, "action": "filesystems"}, true, http.StatusConflict)
	postPath(backupBrowseURL, backupSession, map[string]string{"manifestSha256": manifestDigest, "action": "filesystems", "diskId": compute.NewID()},
		true, http.StatusNotFound)
	must(json.Unmarshal(mutate(http.MethodPost, backupBrowseURL, backupSession, browsePoint, true, http.StatusOK), &filePage))
	if !filePage.ValidFor(compute.RecoveryDiskFileQuery{Backup: &pointSource, BackupDiskID: dataDiskID, Action: "filesystems"}) ||
		backupFileRequests.Load() != 3 {
		t.Fatalf("the selected backup file browser was not delivered by mTLS: %+v", filePage)
	}
	if s.redis != nil {
		exportURL := "/api/v1/hosts/" + host + "/storage/recovery-disk-file-export"
		query := compute.RecoveryDiskFileQuery{Source: recoveryAnalysis, Action: "entry", Device: "/dev/sda1",
			PathBase64: base64.StdEncoding.EncodeToString([]byte("/bevis.bin"))}
		postPath(exportURL, backupSession, query, false, http.StatusForbidden)
		postPath(exportURL, readOnlySession, query, true, http.StatusForbidden)
		postPath(exportURL, otherSession, query, true, http.StatusNotFound)
		if preparedDownload.Load() != nil {
			t.Fatal("an unauthorized download reached the node")
		}
		var prepared compute.RecoveryDownload
		must(json.Unmarshal(mutate(http.MethodPost, exportURL, backupSession, query, true, http.StatusCreated), &prepared))
		if !prepared.Valid() || prepared.Name != "bevis.bin" {
			t.Fatalf("invalid recovered download: %+v", prepared)
		}
		downloadURL := "/api/v1/recovery-files/" + prepared.ID
		read(downloadURL, secondBackupSession, http.StatusNotFound)
		read(downloadURL, otherSession, http.StatusNotFound)
		read(downloadURL, readOnlySession, http.StatusForbidden)
		if file := read(downloadURL, backupSession, http.StatusOK); !bytes.Equal(file, downloadContent) {
			t.Fatal("the recovered file changed during delivery")
		}
		ranged := httptest.NewRequest(http.MethodGet, downloadURL, nil)
		ranged.AddCookie(&http.Cookie{Name: s.cookieName(), Value: backupSession})
		ranged.Header.Set("Range", "bytes=1-2")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, ranged)
		if res.Code != http.StatusPartialContent || res.Header().Get("Content-Range") != "bytes 1-2/4" ||
			res.Header().Get("Content-Disposition") != "attachment; filename=bevis.bin" || !bytes.Equal(res.Body.Bytes(), downloadContent[1:3]) {
			t.Fatalf("the recovered file could not be resumed: %d %v %x", res.Code, res.Header(), res.Body.Bytes())
		}
		must(s.redis.Del(ctx, recoveryGrantKey(owner, backupSession, prepared.ID)).Err())
		read(downloadURL, backupSession, http.StatusNotFound)

		exportPoint := map[string]string{"manifestSha256": manifestDigest, "action": query.Action, "diskId": dataDiskID,
			"device": query.Device, "pathBase64": query.PathBase64}
		postPath(backupExportURL, backupSession, exportPoint, false, http.StatusForbidden)
		postPath(backupExportURL, readOnlySession, exportPoint, true, http.StatusForbidden)
		postPath(backupExportURL, otherSession, exportPoint, true, http.StatusNotFound)
		must(json.Unmarshal(mutate(http.MethodPost, backupExportURL, backupSession, exportPoint, true, http.StatusCreated), &prepared))
		downloadURL = "/api/v1/recovery-files/" + prepared.ID
		read(downloadURL, secondBackupSession, http.StatusNotFound)
		read(downloadURL, otherSession, http.StatusNotFound)
		if file := read(downloadURL, backupSession, http.StatusOK); !bytes.Equal(file, downloadContent) || backupFileRequests.Load() != 4 {
			t.Fatal("backup file delivery changed the file or accepted an unauthorized preparation")
		}
	}
	connectionURL, registrationURL := catalogURL+"/s3/test", catalogURL+"/s3"
	postPath(connectionURL, setupSession, s3Connection, false, http.StatusForbidden)
	postPath(connectionURL, otherSetupSession, s3Connection, true, http.StatusNotFound)
	postPath(connectionURL, backupSession, s3Connection, true, http.StatusForbidden)
	postPath(registrationURL, backupSession, s3Registration, true, http.StatusForbidden)
	postPath(registrationURL, otherSetupSession, s3Registration, true, http.StatusNotFound)
	for _, response := range [][]byte{
		mutate(http.MethodPost, connectionURL, setupSession, s3Connection, true, http.StatusOK),
		mutate(http.MethodPost, registrationURL, setupSession, s3Registration, true, http.StatusOK),
	} {
		var result backup.S3RepositoryCheck
		must(json.Unmarshal(response, &result))
		if !result.Ready || !result.ProbeCleaned || bytes.Contains(response, []byte(s3Connection.SecretKey)) ||
			bytes.Contains(response, []byte(s3Registration.RecoveryIdentity)) {
			t.Fatal("S3 setup exposed credentials or returned an invalid response")
		}
	}
	if setupConnections.Load() != 1 || setupRegistrations.Load() != 1 {
		t.Fatal("an unauthorized request reached the host agent")
	}
	retentionURL := catalogURL + "/" + repositoryID + "/retention"
	retentionPolicy := backup.RetentionPolicy{VMID: vmID, KeepLast: 1}
	schedulesPath := retentionURL + "/policies"
	scheduled := jobs.BackupRetentionPolicyInput{Cron: "0 3 * * *", Policy: retentionPolicy, ReclaimBlocks: true}
	read(schedulesPath, readOnlySession, http.StatusForbidden)
	read(schedulesPath, otherSession, http.StatusNotFound)
	mutate(http.MethodPut, schedulesPath, backupSession, scheduled, false, http.StatusForbidden)
	mutate(http.MethodPut, schedulesPath, readOnlySession, scheduled, true, http.StatusForbidden)
	mutate(http.MethodPut, schedulesPath, otherSession, scheduled, true, http.StatusNotFound)
	var savedRetention jobs.BackupRetentionPolicy
	must(json.Unmarshal(mutate(http.MethodPut, schedulesPath, backupSession, scheduled, true, http.StatusOK), &savedRetention))
	if savedRetention.Enabled || savedRetention.Revision == "" || savedRetention.Policy != retentionPolicy || !savedRetention.ReclaimBlocks {
		t.Fatalf("the stored retention policy differs from the request: %+v", savedRetention)
	}
	mutate(http.MethodPut, schedulesPath, backupSession, scheduled, true, http.StatusConflict)
	scheduled.Revision = savedRetention.Revision
	scheduled.Cron = "*/15 * * * *"
	mutate(http.MethodPut, schedulesPath, backupSession, scheduled, true, http.StatusOK)
	var retentionPolicies []jobs.BackupRetentionPolicy
	must(json.Unmarshal(read(schedulesPath, backupSession, http.StatusOK), &retentionPolicies))
	if len(retentionPolicies) != 1 || retentionPolicies[0].Cron != scheduled.Cron || retentionPolicies[0].Revision == scheduled.Revision {
		t.Fatalf("the retention policy was not updated safely: %+v", retentionPolicies)
	}
	previewRequest := map[string]any{"policy": retentionPolicy}
	postPath(retentionURL+"/preview", readOnlySession, previewRequest, true, http.StatusForbidden)
	postPath(retentionURL+"/preview", backupSession, previewRequest, false, http.StatusForbidden)
	postPath(retentionURL+"/preview", otherSession, previewRequest, true, http.StatusNotFound)
	var preview backup.RetentionPreviewPage
	must(json.Unmarshal(mutate(http.MethodPost, retentionURL+"/preview", backupSession, previewRequest, true, http.StatusOK), &preview))
	if preview.PlanID != retentionPlanID || preview.ExpireCount != 1 || len(preview.Points) != 2 || preview.Points[1].ID != pointID {
		t.Fatalf("unexpected retention preview: %+v", preview)
	}
	postPath(retentionURL+"/preview", backupSession, map[string]any{"policy": retentionPolicy, "asOf": preview.AsOf,
		"expectedPlanId": strings.Repeat("0", 64)}, true, http.StatusConflict)
	retentionRun := backup.RetentionRun{PlanID: preview.PlanID, AsOf: preview.AsOf, Policy: retentionPolicy}
	applyRetention := map[string]any{"id": retentionJobID, "operation": "apply", "run": retentionRun}
	t.Run("backup namespaces", func(t *testing.T) {
		a, tokenA := user(organization, "read-only")
		b, tokenB := user(organization, "read-only")
		const grants = "/api/v1/backup-namespaces"
		first := namespaceMember{Name: "Local repository", Host: host, Repository: repositoryID, User: a.ID, Level: "retention"}
		second := namespaceMember{Name: "SMB copy", Host: host, Repository: copyRepositoryID, User: b.ID, Level: "retention"}
		mutate("PUT", grants, tokenA, first, true, 403)
		mutate("PUT", grants, setupSession, first, false, 403)
		mutate("PUT", grants, setupSession, first, true, 204)
		mutate("PUT", grants, setupSession, second, true, 204)
		for _, pair := range []struct {
			token, own, other string
			keep              int
			member            namespaceMember
		}{
			{tokenA, repositoryID, copyRepositoryID, 3, first},
			{tokenB, copyRepositoryID, repositoryID, 7, second},
		} {
			var memberships []namespaceMember
			must(json.Unmarshal(read(grants, pair.token, 200), &memberships))
			if len(memberships) != 1 || memberships[0] != pair.member {
				t.Fatal("unscoped membership list")
			}
			own, other := catalogURL+"/"+pair.own, catalogURL+"/"+pair.other
			read(catalogURL, pair.token, 403)
			read(own+"/points?offset=25", pair.token, 200)
			read(other+"/points?offset=25", pair.token, 403)
			read(other+"/retention/jobs", pair.token, 403)
			read(other+"/retention/policies", pair.token, 403)
			postPath(other+"/retention/jobs", pair.token, applyRetention, true, 403)
			plan := jobs.BackupRetentionPolicyInput{Cron: "0 2 * * *", Policy: backup.RetentionPolicy{KeepLast: uint16(pair.keep)}}
			mutate("PUT", other+"/retention/policies", pair.token, plan, true, 403)
			mutate("PUT", own+"/retention/policies", pair.token, plan, true, 200)
			var plans []jobs.BackupRetentionPolicy
			must(json.Unmarshal(read(own+"/retention/policies", pair.token, 200), &plans))
			found := false
			for _, p := range plans {
				if p.Policy == plan.Policy {
					found = true
				}
			}
			if !found {
				t.Fatal("namespace policy missing")
			}
		}
		first.Level = "reader"
		mutate("PUT", grants, setupSession, first, true, 204)
		read(catalogURL+"/"+repositoryID+"/points?offset=25", tokenA, 200)
		postPath(retentionURL+"/jobs", tokenA, applyRetention, true, 403)
		first.Level = "none"
		mutate("PUT", grants, setupSession, first, true, 204)
		read(catalogURL+"/"+repositoryID+"/points?offset=25", tokenA, 403)
	})
	postPath(retentionURL+"/jobs", backupSession, applyRetention, false, http.StatusForbidden)
	postPath(retentionURL+"/jobs", readOnlySession, applyRetention, true, http.StatusForbidden)
	postPath(retentionURL+"/jobs", otherSession, applyRetention, true, http.StatusNotFound)
	postPath(retentionURL+"/jobs", backupSession, applyRetention, true, http.StatusAccepted)
	postPath(retentionURL+"/jobs", backupSession, applyRetention, true, http.StatusAccepted)
	postPath(retentionURL+"/jobs", backupSession, map[string]any{"id": retentionJobID, "operation": "collect"}, true, http.StatusConflict)
	postPath(retentionURL+"/jobs", backupSession, map[string]any{"id": protectionJobID, "operation": "protect",
		"change": backup.RetentionProtectionChange{PointID: retainedPoint, ManifestSHA256: manifestDigest, Protection: backup.RetentionProtection{ManualHold: true}}}, true, http.StatusAccepted)
	postPath(retentionURL+"/jobs", backupSession, map[string]any{"id": collectionJobID, "operation": "collect"}, true, http.StatusAccepted)
	_, err = db.Exec(ctx, `UPDATE jobs SET started_at=now()-interval '13 hours' WHERE id=$1`, retentionJobID)
	must(err)
	resetURL := "/api/v1/hosts/" + host + "/vms/" + vmID + "/backup-tracking/reset"
	reset := compute.BackupTrackingReset{Revision: vmRevision, Confirmed: true}
	postPath(resetURL, backupSession, reset, false, http.StatusForbidden)
	postPath(resetURL, readOnlySession, reset, true, http.StatusForbidden)
	postPath(resetURL, otherSession, reset, true, http.StatusNotFound)
	postPath(resetURL, backupSession, compute.BackupTrackingReset{Revision: vmRevision}, true, http.StatusBadRequest)
	postPath(resetURL, backupSession, compute.BackupTrackingReset{Revision: manifestDigest, Confirmed: true}, true, http.StatusConflict)
	var resetReport compute.BackupTrackingReport
	must(json.Unmarshal(mutate(http.MethodPost, resetURL, backupSession, reset, true, http.StatusOK), &resetReport))
	if resetTrackingCalls.Load() != 2 || !resetReport.Valid(vmID) || resetReport.State != compute.BackupTrackingUnconfigured {
		t.Fatalf("unexpected tracking reset dispatches or response: %d %+v", resetTrackingCalls.Load(), resetReport)
	}
	var auditResults []string
	must(db.QueryRow(ctx, `SELECT array_agg(result ORDER BY result)
		FROM audit_logs WHERE organization_id=$1 AND actor_id=$2 AND subject_id=$3 AND action='vm.backup_tracking.reset'`,
		organization, owner.ID, vmID).Scan(&auditResults))
	if strings.Join(auditResults, ",") != "confirmed,rejected" {
		t.Fatalf("tracking reset was not audited: %v", auditResults)
	}
	dataReset := compute.BackupTrackingReset{DiskID: resetDiskID, Revision: vmRevision, Confirmed: true}
	postPath(resetURL, readOnlySession, dataReset, true, http.StatusForbidden)
	postPath(resetURL, backupSession, dataReset, false, http.StatusForbidden)
	postPath(resetURL, backupSession, compute.BackupTrackingReset{DiskID: vmID, Revision: vmRevision, Confirmed: true}, true, http.StatusBadRequest)
	resetReport = compute.BackupTrackingReport{}
	must(json.Unmarshal(mutate(http.MethodPost, resetURL, backupSession, dataReset, true, http.StatusOK), &resetReport))
	if resetTrackingCalls.Load() != 3 || !resetReport.ConfirmsReset(vmID, resetDiskID) || resetReport.State != compute.BackupTrackingActive {
		t.Fatalf("unexpected selected disk reset dispatches or response: %d %+v", resetTrackingCalls.Load(), resetReport)
	}
	var dataAudit string
	must(db.QueryRow(ctx, `SELECT result FROM audit_logs
		WHERE organization_id=$1 AND actor_id=$2 AND subject_id=$3 AND action='vm.data_disk.backup_tracking.reset'`,
		organization, owner.ID, resetDiskID).Scan(&dataAudit))
	if dataAudit != "confirmed" {
		t.Fatalf("selected disk reset was not confirmed in audit: %s", dataAudit)
	}
	schedulesURL := "/api/v1/hosts/" + host + "/backup-check-schedules"
	scheduleURL := catalogURL + "/" + repositoryID + "/check-schedules/" + vmID
	scheduleInput := jobs.BackupCheckScheduleInput{
		Enabled: true, IntervalHours: 24, RestoreCheckSettings: backup.RestoreCheckSettings{
			TimeoutSeconds: 30, Application: "/bin/check-app", Arguments: []string{"pass"},
		},
	}
	mutate(http.MethodPut, scheduleURL, otherSession, scheduleInput, true, http.StatusNotFound)
	mutate(http.MethodPut, scheduleURL, readOnlySession, scheduleInput, true, http.StatusForbidden)
	mutate(http.MethodPut, scheduleURL, backupSession, scheduleInput, false, http.StatusForbidden)
	var schedule jobs.BackupCheckSchedule
	must(json.Unmarshal(mutate(http.MethodPut, scheduleURL, backupSession, scheduleInput, true, http.StatusOK), &schedule))
	if !schedule.Enabled || !agent.ValidID(schedule.Revision) || schedule.RepositoryID != repositoryID || schedule.VMID != vmID {
		t.Fatalf("schedule was not saved for the selected VM: %+v", schedule)
	}
	read(schedulesURL, otherSession, http.StatusNotFound)
	mutate(http.MethodPut, scheduleURL, backupSession, scheduleInput, true, http.StatusConflict)
	scheduleInput.Revision, scheduleInput.Enabled = schedule.Revision, false
	mutate(http.MethodPut, scheduleURL, backupSession, scheduleInput, true, http.StatusOK)
	mutate(http.MethodPut, scheduleURL, backupSession, scheduleInput, true, http.StatusConflict)
	var schedules []jobs.BackupCheckSchedule
	must(json.Unmarshal(read(schedulesURL, backupSession, http.StatusOK), &schedules))
	if len(schedules) != 1 || schedules[0].Enabled || schedules[0].Revision == schedule.Revision {
		t.Fatalf("schedule was not paused with a new revision: %+v", schedules)
	}
	post := func(token, id, digest string, withCSRF bool, status int) {
		t.Helper()
		postPath(verificationURL, token, map[string]string{"id": id, "manifestSha256": digest}, withCSRF, status)
	}
	post(readOnlySession, jobID, manifestDigest, true, http.StatusForbidden)
	post(backupSession, jobID, manifestDigest, false, http.StatusForbidden)
	post(otherSession, jobID, manifestDigest, true, http.StatusNotFound)
	post(backupSession, jobID, manifestDigest, true, http.StatusAccepted)
	post(backupSession, jobID, manifestDigest, true, http.StatusAccepted)
	post(backupSession, jobID, strings.Repeat("b", 64), true, http.StatusConflict)
	failedID := compute.NewID()
	post(backupSession, failedID, strings.Repeat("b", 64), true, http.StatusAccepted)
	remoteVerificationURL := catalogURL + "/" + sftpRepositoryID + "/points/" + pointID + "/verifications"
	remoteVerificationID := compute.NewID()
	remoteVerification := map[string]any{"id": remoteVerificationID, "manifestSha256": manifestDigest, "offsite": true}
	postPath(remoteVerificationURL, backupSession, remoteVerification, true, http.StatusConflict)
	var remoteHistory []jobs.Job
	must(json.Unmarshal(read(remoteVerificationURL+"?offsite=true", backupSession, http.StatusOK), &remoteHistory))
	if len(remoteHistory) != 0 {
		t.Fatalf("an unsupported host persisted a verification job: %+v", remoteHistory)
	}
	_, err = db.Exec(ctx, `UPDATE host_connections SET capabilities=capabilities || '{"vmBackupOffsiteVerify":true}'::jsonb WHERE id=$1`, host)
	must(err)
	must(json.Unmarshal(read("/api/v1/backup-hosts", backupSession, http.StatusOK), &hosts))
	if len(hosts) != 1 || !hosts[0].OffsiteVerificationAvailable {
		t.Fatalf("off-site verification capability was not published: %+v", hosts)
	}
	postPath(remoteVerificationURL, readOnlySession, remoteVerification, true, http.StatusForbidden)
	postPath(remoteVerificationURL, backupSession, remoteVerification, false, http.StatusForbidden)
	postPath(remoteVerificationURL, otherSession, remoteVerification, true, http.StatusNotFound)
	postPath(remoteVerificationURL, backupSession, remoteVerification, true, http.StatusAccepted)
	postPath(remoteVerificationURL, backupSession, remoteVerification, true, http.StatusAccepted)
	remoteVerification["offsite"] = false
	postPath(remoteVerificationURL, backupSession, remoteVerification, true, http.StatusConflict)
	read(remoteVerificationURL+"?offsite=invalid", backupSession, http.StatusBadRequest)
	must(json.Unmarshal(read(remoteVerificationURL, backupSession, http.StatusOK), &remoteHistory))
	if len(remoteHistory) != 0 {
		t.Fatalf("the local history included an off-site verification: %+v", remoteHistory)
	}
	must(json.Unmarshal(read(remoteVerificationURL+"?offsite=true", otherSession, http.StatusOK), &remoteHistory))
	if len(remoteHistory) != 0 {
		t.Fatal("another organization received off-site history")
	}

	queued, err := jobService.BackupVerificationHistory(ctx, organization, host, repositoryID, pointID, false)
	must(err)
	if len(queued) != 2 {
		t.Fatalf("expected two persisted verification jobs after replay: %+v", queued)
	}
	var sources []inventory.BackupVM
	sourcesURL := "/api/v1/hosts/" + host + "/backup-source-vms"
	must(json.Unmarshal(read(sourcesURL, backupSession, http.StatusOK), &sources))
	if len(sources) != 1 || sources[0].ID != vmID || sources[0].Revision != vmRevision {
		t.Fatalf("creation source list included an ineligible VM or omitted a revision: %+v", sources)
	}
	must(json.Unmarshal(read(sourcesURL+"?forPlan=1", backupSession, http.StatusOK), &sources))
	if len(sources) != 2 {
		t.Fatalf("the plan picker omitted an eligible source: %+v", sources)
	}
	creationURL := catalogURL + "/" + repositoryID + "/creations"
	createID := compute.NewID()
	create := map[string]string{"id": createID, "vmId": vmID, "revision": vmRevision}
	postPath(creationURL, otherSession, create, true, http.StatusNotFound)
	postPath(creationURL, readOnlySession, create, true, http.StatusForbidden)
	_, err = db.Exec(ctx, "UPDATE host_connections SET status='unreachable' WHERE id=$1", host)
	must(err)
	var unavailable errorResponse
	must(json.Unmarshal(mutate(http.MethodPost, creationURL, backupSession, create, true, http.StatusConflict), &unavailable))
	if unavailable.Code != "backup_create_unavailable" {
		t.Fatalf("unexpected backup error while the host inventory is stale: %+v", unavailable)
	}
	postPath("/api/v1/hosts/"+host+"/refresh", setupSession, nil, true, http.StatusNoContent)
	postPath(creationURL, backupSession, create, true, http.StatusAccepted)
	postPath(creationURL, backupSession, create, true, http.StatusAccepted)
	postPath(creationURL, backupSession, map[string]string{"id": compute.NewID(), "vmId": vmID, "revision": vmRevision}, true, http.StatusConflict)
	if _, err := jobService.SubmitPower(ctx, owner, host, compute.NewID(), jobs.PowerRequest{VMID: vmID, Action: compute.PowerStart}, true); !errors.Is(err, jobs.ErrPowerBusy) {
		t.Fatalf("a pending backup did not reserve the source VM: %v", err)
	}
	var target inventory.BackupRestoreTarget
	targetURL := "/api/v1/hosts/" + host + "/backup-restore-target"
	must(json.Unmarshal(read(targetURL, backupSession, http.StatusOK), &target))
	if !target.Available || !target.NetworkMapping || len(target.PortGroups) != 1 ||
		target.PortGroups[0].Generation != destinationGeneration || !slices.Equal(target.DataStores, []backup.LocalBackupStorage{localDataStore}) {
		t.Fatalf("incorrect available restore target: %+v", target)
	}
	read(targetURL, otherSession, http.StatusNotFound)
	restoreURL := catalogURL + "/" + repositoryID + "/points/" + pointID + "/restores"
	restoreID := compute.NewID()
	restore := func(id, generation string) map[string]any {
		return map[string]any{"id": id, "manifestSha256": manifestDigest, "name": "Restored VM", "networkVlan": 1, "networkGeneration": generation}
	}
	postPath(restoreURL, backupSession, restore(vmID, destinationGeneration), true, http.StatusConflict)
	postPath(restoreURL, backupSession, restore(restoreID, strings.Repeat("1", 64)), true, http.StatusConflict)
	postPath(restoreURL, readOnlySession, restore(restoreID, destinationGeneration), true, http.StatusForbidden)
	postPath(restoreURL, backupSession, restore(restoreID, destinationGeneration), false, http.StatusForbidden)
	postPath(restoreURL, otherSession, restore(restoreID, destinationGeneration), true, http.StatusNotFound)
	mappings := []network.VMNetworkMapping{{Slot: 1, VLAN: 1, Generation: strings.Repeat("1", 64)}, {Slot: 3}}
	restoreWithAdapters := restore(restoreID, destinationGeneration)
	restoreWithAdapters["additionalNetworks"] = mappings
	restoreWithAdapters["dataStorageId"] = "invalid"
	postPath(restoreURL, backupSession, restoreWithAdapters, true, http.StatusBadRequest)
	restoreWithAdapters["dataStorageId"] = compute.NewID()
	var unavailableDataStore struct{ Code string }
	must(json.Unmarshal(mutate(http.MethodPost, restoreURL, backupSession, restoreWithAdapters, true, http.StatusConflict), &unavailableDataStore))
	if unavailableDataStore.Code != backup.RestoreDataStorageUnavailable {
		t.Fatalf("unexpected data store rejection: %+v", unavailableDataStore)
	}
	restoreWithAdapters["dataStorageId"] = localDataStore.ID
	postPath(restoreURL, backupSession, restoreWithAdapters, true, http.StatusConflict)
	mappings[0].Generation = destinationGeneration
	postPath(restoreURL, backupSession, restoreWithAdapters, true, http.StatusAccepted)
	postPath(restoreURL, backupSession, restoreWithAdapters, true, http.StatusAccepted)
	postPath(restoreURL, backupSession, restore(restoreID, destinationGeneration), true, http.StatusConflict)
	diskRestoreURL := catalogURL + "/" + repositoryID + "/points/" + pointID + "/disk-restores"
	diskStorageURL := "/api/v1/hosts/" + host + "/backup-disk-restore-targets"
	read(diskStorageURL, readOnlySession, http.StatusForbidden)
	read(diskStorageURL, otherSession, http.StatusNotFound)
	var diskTargets []backup.LocalBackupStorage
	must(json.Unmarshal(read(diskStorageURL, backupSession, http.StatusOK), &diskTargets))
	if len(diskTargets) != 1 || diskTargets[0].ID != diskRestoreStorageID || !diskTargets[0].ExternalDrive {
		t.Fatalf("unexpected disk restore targets: %+v", diskTargets)
	}
	diskRestoreID := compute.NewID()
	diskRestore := map[string]string{"id": diskRestoreID, "manifestSha256": manifestDigest, "diskId": dataDiskID, "storageId": diskRestoreStorageID}
	postPath(diskRestoreURL, readOnlySession, diskRestore, true, http.StatusForbidden)
	postPath(diskRestoreURL, backupSession, diskRestore, false, http.StatusForbidden)
	postPath(diskRestoreURL, otherSession, diskRestore, true, http.StatusNotFound)
	postPath(diskRestoreURL, backupSession, diskRestore, true, http.StatusAccepted)
	postPath(diskRestoreURL, backupSession, diskRestore, true, http.StatusAccepted)
	diskRestore["diskId"] = compute.NewID()
	postPath(diskRestoreURL, backupSession, diskRestore, true, http.StatusConflict)
	missingDiskRestoreID := compute.NewID()
	diskRestore["id"] = missingDiskRestoreID
	postPath(diskRestoreURL, backupSession, diskRestore, true, http.StatusAccepted)
	offsiteDiskRestoreURL := catalogURL + "/" + sftpRepositoryID + "/points/" + pointID + "/disk-restores"
	offsiteDiskRestoreID := compute.NewID()
	offsiteDiskRestore := map[string]any{"id": offsiteDiskRestoreID, "manifestSha256": manifestDigest, "diskId": dataDiskID, "offsite": true}
	postPath(offsiteDiskRestoreURL, readOnlySession, offsiteDiskRestore, true, http.StatusForbidden)
	postPath(offsiteDiskRestoreURL, backupSession, offsiteDiskRestore, true, http.StatusAccepted)
	postPath(offsiteDiskRestoreURL, backupSession, offsiteDiskRestore, true, http.StatusAccepted)
	checkURL := catalogURL + "/" + repositoryID + "/points/" + pointID + "/checks"
	checkID, appFailureID := compute.NewID(), compute.NewID()
	check := func(id, argument string, timeout int) map[string]any {
		return map[string]any{"id": id, "manifestSha256": manifestDigest, "timeoutSeconds": timeout, "application": "/bin/check-app", "arguments": []string{argument}}
	}
	postPath(checkURL, readOnlySession, check(checkID, "pass", 30), true, http.StatusForbidden)
	postPath(checkURL, backupSession, check(checkID, "pass", 30), false, http.StatusForbidden)
	postPath(checkURL, otherSession, check(checkID, "pass", 30), true, http.StatusNotFound)
	postPath(checkURL, backupSession, check(checkID, "pass", 1801), true, http.StatusBadRequest)
	postPath(checkURL, backupSession, check(checkID, "pass", 30), true, http.StatusAccepted)
	postPath(checkURL, backupSession, check(checkID, "pass", 30), true, http.StatusAccepted)
	postPath(checkURL, backupSession, check(checkID, "fail", 30), true, http.StatusConflict)
	postPath(checkURL, backupSession, check(appFailureID, "fail", 30), true, http.StatusConflict)
	copyURL := catalogURL + "/" + repositoryID + "/points/" + pointID + "/copies"
	copyID := compute.NewID()
	copyBody := map[string]string{"id": copyID, "manifestSha256": manifestDigest, "destinationRepositoryId": repositoryID}
	postPath(copyURL, backupSession, copyBody, true, http.StatusBadRequest)
	copyBody["destinationRepositoryId"] = copyRepositoryID
	postPath(copyURL, readOnlySession, copyBody, true, http.StatusForbidden)
	postPath(copyURL, backupSession, copyBody, false, http.StatusForbidden)
	postPath(copyURL, otherSession, copyBody, true, http.StatusNotFound)
	postPath(copyURL, backupSession, copyBody, true, http.StatusAccepted)
	postPath(copyURL, backupSession, copyBody, true, http.StatusAccepted)
	worker, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		jobService.Run(worker, log, jobs.VerifyBackup, jobs.RetainBackups, jobs.CreateBackup, jobs.RestoreBackup, jobs.RestoreBackupDisk, jobs.PrepareBackupFiles, jobs.CheckBackup, jobs.CopyBackup, jobs.FilesystemSnapshot, jobs.FilesystemSnapshotRestore)
	}()
	defer func() { stop(); <-done }()
	t.Run("prepare offsite files through management", func(t *testing.T) {
		point := catalogURL + "/" + sftpRepositoryID + "/points/" + pointID
		preparation := point + "/file-preparations"
		input := map[string]string{"id": offsitePreparationID, "manifestSha256": manifestDigest}
		query := map[string]string{
			"action": "filesystems", "offsiteStageId": offsitePreparationID, "manifestSha256": manifestDigest, "diskId": dataDiskID,
		}
		before := backupFileRequests.Load()
		postPath(preparation, readOnlySession, input, true, http.StatusForbidden)
		postPath(preparation, backupSession, input, false, http.StatusForbidden)
		postPath(preparation, otherSession, input, true, http.StatusNotFound)
		postPath(point+"/files", backupSession, query, true, http.StatusGone)
		postPath(preparation, backupSession, input, true, http.StatusAccepted)
		postPath(preparation, backupSession, input, true, http.StatusAccepted)
		var receipt backup.FilePreparationReceipt
		for until := time.Now().Add(15 * time.Second); ; {
			var history []jobs.Job
			must(json.Unmarshal(read(preparation, backupSession, http.StatusOK), &history))
			if len(history) == 1 && history[0].ID == offsitePreparationID && history[0].Status == "completed" {
				if history[0].Phase != "backup_file_prepare_on_host" || offsitePreparationCalls.Load() != 2 {
					t.Fatalf("the job did not resume after reporting pending: %+v", history[0])
				}
				must(json.Unmarshal(history[0].Result, &receipt))
				break
			}
			if time.Now().After(until) {
				t.Fatalf("file preparation job did not settle: %+v", history)
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !receipt.Valid(offsitePreparationID, offsiteFileSource) || len(receipt.Disks.DataDisks) != 1 || receipt.Disks.DataDisks[0].ID != dataDiskID {
			t.Fatalf("invalid prepared disk layout: %+v", receipt)
		}
		for _, session := range []string{setupSession, otherSession} {
			var history []jobs.Job
			must(json.Unmarshal(read(preparation, session, http.StatusOK), &history))
			if len(history) != 0 {
				t.Fatalf("another user saw the preparation: %+v", history)
			}
			postPath(point+"/files", session, query, true, http.StatusGone)
		}
		query["manifestSha256"] = strings.Repeat("b", 64)
		postPath(point+"/files", backupSession, query, true, http.StatusGone)
		query["manifestSha256"] = manifestDigest
		if backupFileRequests.Load() != before {
			t.Fatal("an unbound preparation reached the host")
		}
		postPath(point+"/files", backupSession, query, true, http.StatusOK)
		mountOffsite := map[string]string{"action": "start", "manifestSha256": manifestDigest, "diskId": dataDiskID,
			"device": "/dev/sda1", "offsiteStageId": offsitePreparationID}
		postPath(point+"/mount", setupSession, mountOffsite, true, http.StatusGone)
		postPath(point+"/mount", backupSession, mountOffsite, true, http.StatusOK)
		if started := mountRequest.Load(); started == nil || started.Selection.Source != offsiteFileSource ||
			started.Selection.OffsiteStageID != offsitePreparationID {
			t.Fatalf("the offsite preparation was not bound to the mount request: %+v", started)
		}
		if s.redis != nil {
			query["action"] = "entry"
			query["device"] = "/dev/sda1"
			query["pathBase64"] = base64.StdEncoding.EncodeToString([]byte("/bevis.bin"))
			var file compute.RecoveryDownload
			must(json.Unmarshal(mutate(http.MethodPost, point+"/file-export", backupSession, query, true, http.StatusCreated), &file))
			link := "/api/v1/recovery-files/" + file.ID
			read(link, secondBackupSession, http.StatusNotFound)
			if data := read(link, backupSession, http.StatusOK); !bytes.Equal(data, downloadContent) {
				t.Fatalf("unexpected offsite recovery file: %x", data)
			}
		}
		receipt.PreparedAt = time.Now().UTC().Add(-time.Hour)
		receipt.ExpiresAt = receipt.PreparedAt.Add(backup.FilePreparationLifetime)
		must(func() error {
			_, err := db.Exec(ctx, "UPDATE jobs SET result=$2 WHERE id=$1", offsitePreparationID, receipt)
			return err
		}())
		postPath(point+"/files", backupSession, query, true, http.StatusGone)
		postPath(point+"/mount", backupSession, stopMount, true, http.StatusOK)
		postPath(point+"/mount", backupSession, mountOffsite, true, http.StatusGone)
	})
	deadline := time.Now().Add(15 * time.Second)
	t.Run("retention replays the approved request", func(t *testing.T) {
		getJob := func(id, status string) jobs.Job {
			t.Helper()
			for wait := time.Now().Add(15 * time.Second); ; {
				var history []jobs.Job
				must(json.Unmarshal(read(retentionURL+"/jobs", backupSession, http.StatusOK), &history))
				for _, job := range history {
					if job.ID == id && job.Status == status {
						return job
					}
				}
				if time.Now().After(wait) {
					t.Fatalf("job %s never reached %s: %+v", id, status, history)
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		if pending := getJob(retentionJobID, "recovery_required"); pending.ErrorCode != "backup_retention_unknown" {
			t.Fatalf("retention should await same-job recovery: %+v", pending)
		}
		resumeURL := "/api/v1/jobs/" + retentionJobID + "/resume-backup-retention"
		postPath(resumeURL, otherSession, map[string]any{}, true, http.StatusNotFound)
		postPath(resumeURL, readOnlySession, map[string]any{}, true, http.StatusForbidden)
		resumeRetention.Store(true)
		postPath(resumeURL, backupSession, map[string]any{}, true, http.StatusNoContent)
		var receipt backup.RetentionReceipt
		must(json.Unmarshal(getJob(retentionJobID, "completed").Result, &receipt))
		if receipt.PlanID != preview.PlanID || receipt.ExpiredCount != 1 || retentionCalls.Load() != 2 {
			t.Fatalf("retention did not resume the same approval: %+v", receipt)
		}
		must(json.Unmarshal(getJob(protectionJobID, "completed").Result, &receipt))
		if receipt.Protection == nil || !receipt.Protection.ManualHold {
			t.Fatalf("protection result was lost: %+v", receipt)
		}
		must(json.Unmarshal(getJob(collectionJobID, "completed").Result, &receipt))
		if receipt.Collection == nil || receipt.Collection.RemovedStoredBytes != 512 {
			t.Fatalf("collection result was lost: %+v", receipt)
		}
	})
	deadline = time.Now().Add(15 * time.Second)
	for {
		var history []jobs.Job
		must(json.Unmarshal(read(verificationURL, backupSession, http.StatusOK), &history))
		if len(history) == 2 && history[0].ID == failedID && history[0].Status == "failed" && history[1].ID == jobID && history[1].Status == "completed" {
			var receipt backup.VerificationReceipt
			must(json.Unmarshal(history[1].Result, &receipt))
			if receipt.ManifestSHA256 != manifestDigest || receipt.Files != 2 || history[0].ErrorCode != "backup_catalog_integrity" {
				t.Fatalf("unexpected verification outcomes: %+v, %+v", receipt, history[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("verification history did not settle: %+v", history)
		}
		time.Sleep(200 * time.Millisecond)
	}
	for {
		must(json.Unmarshal(read(remoteVerificationURL+"?offsite=true", backupSession, http.StatusOK), &remoteHistory))
		if len(remoteHistory) == 1 && remoteHistory[0].ID == remoteVerificationID && remoteHistory[0].Status == "completed" {
			var receipt backup.VerificationReceipt
			must(json.Unmarshal(remoteHistory[0].Result, &receipt))
			if !receipt.Offsite || receipt.RepositoryID != sftpRepositoryID || receipt.PointID != pointID ||
				receipt.ManifestSHA256 != manifestDigest || receipt.Files != 2 {
				t.Fatalf("unexpected off-site verification result: %+v", receipt)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("off-site verification history did not settle: %+v", remoteHistory)
		}
		time.Sleep(200 * time.Millisecond)
	}
	var hidden []jobs.Job
	must(json.Unmarshal(read(verificationURL, otherSession, http.StatusOK), &hidden))
	if len(hidden) != 0 {
		t.Fatal("another organization received verification history")
	}
	for {
		var history []jobs.Job
		must(json.Unmarshal(read(creationURL, backupSession, http.StatusOK), &history))
		if len(history) == 1 && history[0].ID == createID && history[0].Status == "completed" {
			var receipt backup.CreationReceipt
			must(json.Unmarshal(history[0].Result, &receipt))
			if receipt.PointID != createID || receipt.Revision != vmRevision || receipt.ManifestSHA256 != manifestDigest {
				t.Fatalf("unexpected backup receipt: %+v", receipt)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("backup creation history did not settle: %+v", history)
		}
		time.Sleep(200 * time.Millisecond)
	}
	for {
		var history []jobs.Job
		must(json.Unmarshal(read(restoreURL, backupSession, http.StatusOK), &history))
		if len(history) == 1 && history[0].ID == restoreID && history[0].Status == "completed" {
			var receipt backup.RestoreReceipt
			must(json.Unmarshal(history[0].Result, &receipt))
			if receipt.VMID != restoreID || receipt.VMName != "Restored VM" || receipt.NetworkGeneration != destinationGeneration ||
				receipt.DataStorageID != localDataStore.ID || !slices.Equal(receipt.AdditionalNetworks.Items(), mappings) {
				t.Fatalf("unexpected restore receipt: %+v", receipt)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("backup restoration history did not settle: %+v", history)
		}
		time.Sleep(200 * time.Millisecond)
	}
	observed, err := inventoryService.List(ctx, organization)
	must(err)
	var registered bool
	for _, resource := range observed.Resources {
		if resource.ExternalID == restoreID && resource.Kind == "vm" && resource.Status == "stopped" {
			registered = true
		}
	}
	if !registered {
		t.Fatal("the restored VM was not refreshed into the host inventory")
	}
	t.Run("restore encrypted point on another host", func(t *testing.T) {
		targetAgentID, targetRepositoryID, cloneID := compute.NewID(), compute.NewID(), compute.NewID()
		existingID, replacementJobID := compute.NewID(), compute.NewID()
		mountedVMID, mountedReplacementID := compute.NewID(), compute.NewID()
		var allowMountedReplacement atomic.Bool
		targetStore := backup.LocalBackupStorage{ID: compute.NewID(), Name: "DR mounted store", FreeBytes: 16 << 30, CapacityBytes: 32 << 30}
		var datastoreUnavailable atomic.Bool
		var allowReplacement atomic.Bool
		var replacementCalls atomic.Int32
		group := network.PortGroup{VLAN: 220, Name: "Destination site network", Generation: network.GroupRevision("restore-destination")}
		var calls atomic.Int32
		var restored atomic.Pointer[agent.Resource]
		targetSource := backup.VerificationRequest{
			RepositoryID: targetRepositoryID, PointID: pointID, ManifestSHA256: manifestDigest, Offsite: true,
		}
		targetHandler, err := agent.Handler(token, targetAgentID, func(context.Context) (agent.Snapshot, error) {
			snapshot := agent.Snapshot{Protocol: agent.ProtocolVersion, AgentID: targetAgentID,
				Hostname: "disaster-recovery", Version: "ci", Kernel: "6.12",
				Capabilities: agent.Capabilities{QEMU: agent.Runtime{Available: true}, VMCreate: true, VMRestore: true, VMRestoreOffsite: true,
					VMRestoreNetworkMapping: true, VMRestoreReplacement: true, VMRestoreDataStores: []backup.LocalBackupStorage{targetStore},
					VMRestoreMountedReplace: allowMountedReplacement.Load(),
					PortGroups:              []network.PortGroup{group}},
				Resources: []agent.Resource{
					{Kind: "host", ExternalID: targetAgentID, Name: "Recovery host", Node: "disaster-recovery", Status: "online"},
					{Kind: "vm", ExternalID: existingID, Name: "Existing destination", Node: "disaster-recovery", Status: "stopped", ConfigurationRevision: vmRevision},
					{Kind: "vm", ExternalID: mountedVMID, Name: "Mounted data destination", Node: "disaster-recovery", Status: "stopped",
						ConfigurationRevision: vmRevision, DataDiskController: true,
						DataDisks: []agent.VMDataDiskResource{{VMDataDisk: compute.VMDataDisk{ID: dataDiskID, Slot: 2, SizeGiB: 2, StorageID: targetStore.ID}}}},
				},
			}
			if vm := restored.Load(); vm != nil {
				snapshot.Resources = append(snapshot.Resources, *vm)
			}
			return snapshot, nil
		}, nil, nil, nil, nil, nil, nil, nil, agent.NativeOperations{
			BackupCatalog: func(context.Context, string, backup.CatalogQuery) (backup.Catalog, error) {
				return backup.Catalog{Repositories: []backup.RepositorySummary{
					{ID: targetRepositoryID, Name: "Shared copy", Kind: "sftp", FormatVersion: backup.Version, Available: true},
				}}, nil
			},
			ListLocalBackupStorage: func(context.Context, string, struct{}) ([]backup.LocalBackupStorage, error) {
				if datastoreUnavailable.Load() {
					return []backup.LocalBackupStorage{localDataStore}, nil
				}
				current := targetStore
				current.FreeBytes -= 1 << 30
				return []backup.LocalBackupStorage{localDataStore, current}, nil
			},
			RestoreBackup: func(_ context.Context, id string, input backup.RestoreRequest) (backup.RestoreStatus, error) {
				if input.VerificationRequest != targetSource {
					return backup.RestoreStatus{State: "failed", ErrorCode: "backup_catalog_integrity"}, nil
				}
				if input.VMID == mountedVMID {
					if id != mountedReplacementID || input.ReplaceRevision != vmRevision || input.ConfirmName != "Mounted data destination" ||
						input.DataStorageID != "" {
						t.Errorf("mounted replacement dispatch did not match approval: %s %+v", id, input)
						return backup.RestoreStatus{State: "failed", ErrorCode: "backup_restore_target_changed"}, nil
					}
					return backup.RestoreStatus{State: "completed", Receipt: &backup.RestoreReceipt{
						RestoreRequest: input, VMID: mountedVMID, VMName: input.ConfirmName, RestoredAt: time.Now().UTC(), VirtualBytes: 512,
					}}, nil
				}
				if input.VMID != "" {
					replacementCalls.Add(1)
					if id != replacementJobID || input.VMID != existingID || input.ReplaceRevision != vmRevision || input.ConfirmName != "Existing destination" {
						t.Errorf("replacement dispatch did not match approval: %s %+v", id, input)
						return backup.RestoreStatus{State: "failed", ErrorCode: "backup_restore_target_changed"}, nil
					}
					if !allowReplacement.Load() {
						return backup.RestoreStatus{State: "pending"}, nil
					}
					return backup.RestoreStatus{State: "completed", Receipt: &backup.RestoreReceipt{
						RestoreRequest: input, VMID: existingID, VMName: input.ConfirmName, RestoredAt: time.Now().UTC(), VirtualBytes: 512,
					}}, nil
				}
				items := input.AdditionalNetworks.Items()
				if input.DataStorageID != targetStore.ID {
					return backup.RestoreStatus{State: "failed", ErrorCode: backup.RestoreDataStorageUnavailable}, nil
				}
				if id != cloneID || input.NetworkVLAN != group.VLAN || input.NetworkGeneration != group.Generation ||
					!slices.Equal(items, []network.VMNetworkMapping{{Slot: 1, VLAN: group.VLAN, Generation: group.Generation}, {Slot: 3}}) {
					return backup.RestoreStatus{State: "failed", ErrorCode: "backup_restore_network_mapping"}, nil
				}
				if calls.Add(1) == 1 {
					return backup.RestoreStatus{State: "pending"}, nil
				}
				restored.Store(&agent.Resource{Kind: "vm", ExternalID: id, Name: input.Name, Node: "disaster-recovery", Status: "stopped",
					NetworkVLAN: input.NetworkVLAN, NetworkGeneration: input.NetworkGeneration, ConfigurationRevision: vmRevision})
				return backup.RestoreStatus{State: "completed", Receipt: &backup.RestoreReceipt{
					RestoreRequest: input, VMID: id, VMName: input.Name, RestoredAt: time.Now().UTC(), VirtualBytes: 512,
				}}, nil
			},
		})
		must(err)
		targetNode := httptest.NewUnstartedServer(targetHandler)
		targetNode.TLS = controller.Clone()
		targetNode.StartTLS()
		defer targetNode.Close()
		targetID, err := inventoryService.Register(ctx, owner, inventory.RegisterInput{Name: "Recovery host", Datacenter: "Disaster recovery",
			Endpoint: targetNode.URL, Token: token, TLS: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: targetNode.Certificate().Raw}))})
		must(err)
		targetBase := "/api/v1/hosts/" + targetID
		var catalog backup.Catalog
		must(json.Unmarshal(read(targetBase+"/backup-repositories", backupSession, http.StatusOK), &catalog))
		if len(catalog.Repositories) != 1 || catalog.Repositories[0].ID != targetRepositoryID {
			t.Fatalf("the destination did not expose its own repository: %+v", catalog)
		}
		var destination inventory.BackupRestoreTarget
		must(json.Unmarshal(read(targetBase+"/backup-restore-target", backupSession, http.StatusOK), &destination))
		if !destination.Available || !destination.Offsite || !destination.NetworkMapping || !slices.Equal(destination.PortGroups, []network.PortGroup{group}) {
			t.Fatalf("the destination did not expose its own network: %+v", destination)
		}
		if len(destination.DataStores) != 1 || destination.DataStores[0].ID != targetStore.ID ||
			destination.DataStores[0].FreeBytes != targetStore.FreeBytes-(1<<30) {
			t.Fatalf("the destination did not expose only its own live datastore: %+v", destination.DataStores)
		}
		datastoreUnavailable.Store(true)
		var unavailable inventory.BackupRestoreTarget
		must(json.Unmarshal(read(targetBase+"/backup-restore-target", backupSession, http.StatusOK), &unavailable))
		if !unavailable.Available || len(unavailable.DataStores) != 0 {
			t.Fatalf("an unmounted datastore was offered or blocked local restore: %+v", unavailable)
		}
		datastoreUnavailable.Store(false)
		destinationURL := targetBase + "/backup-repositories/" + targetRepositoryID + "/points/" + pointID + "/restores"
		input := map[string]any{"id": cloneID, "manifestSha256": manifestDigest, "offsite": true, "name": "Recovered at second site",
			"networkVlan": group.VLAN, "networkGeneration": group.Generation, "dataStorageId": localDataStore.ID,
			"additionalNetworks": []network.VMNetworkMapping{{Slot: 1, VLAN: group.VLAN, Generation: group.Generation}, {Slot: 3}}}
		postPath(destinationURL, otherSession, input, true, http.StatusNotFound)
		postPath(destinationURL, readOnlySession, input, true, http.StatusForbidden)
		postPath(restoreURL, backupSession, input, true, http.StatusConflict)
		var wrongHostStore struct{ Code string }
		must(json.Unmarshal(mutate(http.MethodPost, destinationURL, backupSession, input, true, http.StatusConflict), &wrongHostStore))
		if wrongHostStore.Code != backup.RestoreDataStorageUnavailable {
			t.Fatalf("the source datastore was accepted on another host: %+v", wrongHostStore)
		}
		input["dataStorageId"] = targetStore.ID
		input["networkGeneration"] = destinationGeneration
		postPath(destinationURL, backupSession, input, true, http.StatusConflict)
		input["networkGeneration"] = group.Generation
		postPath(destinationURL, backupSession, input, true, http.StatusAccepted)
		postPath(destinationURL, backupSession, input, true, http.StatusAccepted)
		end := time.Now().Add(15 * time.Second)
		for {
			var history []jobs.Job
			must(json.Unmarshal(read(destinationURL, backupSession, http.StatusOK), &history))
			if len(history) == 1 && history[0].Status == "completed" {
				var receipt backup.RestoreReceipt
				must(json.Unmarshal(history[0].Result, &receipt))
				if history[0].HostID != targetID || history[0].ID != cloneID || calls.Load() != 2 ||
					receipt.VerificationRequest != targetSource || receipt.VMID != cloneID || receipt.NetworkGeneration != group.Generation ||
					receipt.DataStorageID != targetStore.ID {
					t.Fatalf("incorrect destination restore receipt: %+v / %+v", history[0], receipt)
				}
				break
			}
			if time.Now().After(end) {
				t.Fatalf("destination restore did not complete: %+v", history)
			}
			time.Sleep(100 * time.Millisecond)
		}
		var location string
		must(db.QueryRow(ctx, "SELECT host_id::text FROM host_resources WHERE kind='vm' AND present AND external_id=$1", cloneID).Scan(&location))
		if location != targetID {
			t.Fatalf("recovered VM appeared on the wrong host: %s", location)
		}
		if destination.CanReplace || len(destination.ReplacementVMs) != 0 {
			t.Fatalf("backup-only user may not select a VM for replacement: %+v", destination)
		}
		must(json.Unmarshal(read(targetBase+"/backup-restore-target", setupSession, http.StatusOK), &destination))
		if !destination.CanReplace || !slices.Contains(destination.ReplacementVMs,
			inventory.BackupReplacementVM{BackupVM: inventory.BackupVM{ID: existingID, Name: "Existing destination", Revision: vmRevision}}) {
			t.Fatalf("replacement target was missing: %+v", destination)
		}
		if slices.ContainsFunc(destination.ReplacementVMs, func(vm inventory.BackupReplacementVM) bool { return vm.ID == mountedVMID }) {
			t.Fatalf("mounted data VM was offered as a replacement target: %+v", destination)
		}
		overwrite := map[string]any{"id": replacementJobID, "manifestSha256": manifestDigest, "offsite": true,
			"replaceVmId": existingID, "replaceRevision": vmRevision}
		postPath(destinationURL, setupSession, overwrite, true, http.StatusBadRequest)
		overwrite["confirmName"] = "Another VM"
		postPath(destinationURL, setupSession, overwrite, true, http.StatusConflict)
		overwrite["confirmName"] = "Existing destination"
		overwrite["dataStorageId"] = targetStore.ID
		postPath(destinationURL, setupSession, overwrite, true, http.StatusBadRequest)
		delete(overwrite, "dataStorageId")
		overwrite["replaceVmId"], overwrite["confirmName"] = mountedVMID, "Mounted data destination"
		var mountedUnsupported struct{ Code string }
		must(json.Unmarshal(mutate(http.MethodPost, destinationURL, setupSession, overwrite, true, http.StatusConflict), &mountedUnsupported))
		if mountedUnsupported.Code != "backup_restore_target_unsupported" {
			t.Fatalf("mounted data replacement returned %+v", mountedUnsupported)
		}
		allowMountedReplacement.Store(true)
		postPath(targetBase+"/refresh", setupSession, nil, true, http.StatusNoContent)
		must(json.Unmarshal(read(targetBase+"/backup-restore-target", setupSession, http.StatusOK), &destination))
		if !slices.ContainsFunc(destination.ReplacementVMs, func(vm inventory.BackupReplacementVM) bool {
			return vm.ID == mountedVMID && vm.MountedDataDisks
		}) {
			t.Fatalf("mount-aware agent did not expose the mounted replacement target: %+v", destination)
		}
		overwrite["id"] = mountedReplacementID
		postPath(destinationURL, backupSession, overwrite, true, http.StatusForbidden)
		postPath(destinationURL, setupSession, overwrite, true, http.StatusAccepted)
		for end := time.Now().Add(15 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			var history []jobs.Job
			must(json.Unmarshal(read(destinationURL, backupSession, http.StatusOK), &history))
			if i := slices.IndexFunc(history, func(job jobs.Job) bool {
				return job.ID == mountedReplacementID && job.Status == "completed"
			}); i >= 0 {
				var receipt backup.RestoreReceipt
				must(json.Unmarshal(history[i].Result, &receipt))
				if receipt.VMID != mountedVMID {
					t.Fatalf("mounted replacement returned the wrong VM: %+v", receipt)
				}
				break
			}
			if time.Now().After(end) {
				t.Fatalf("mounted replacement did not complete: %+v", history)
			}
		}
		overwrite["id"] = replacementJobID
		overwrite["replaceVmId"], overwrite["confirmName"] = existingID, "Existing destination"
		postPath(destinationURL, backupSession, overwrite, true, http.StatusForbidden)
		postPath(destinationURL, otherSetupSession, overwrite, true, http.StatusNotFound)
		overwrite["replaceRevision"] = strings.Repeat("3", 64)
		postPath(destinationURL, setupSession, overwrite, true, http.StatusConflict)
		overwrite["replaceRevision"] = vmRevision
		postPath(destinationURL, setupSession, overwrite, false, http.StatusForbidden)
		postPath(destinationURL, setupSession, overwrite, true, http.StatusAccepted)
		postPath(destinationURL, setupSession, overwrite, true, http.StatusAccepted)
		overwrite["id"] = compute.NewID()
		postPath(destinationURL, setupSession, overwrite, true, http.StatusConflict)
		for end := time.Now().Add(10 * time.Second); replacementCalls.Load() == 0; time.Sleep(100 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("no replacement dispatch")
			}
		}
		_, err = db.Exec(ctx, "UPDATE jobs SET started_at=now()-interval '25 hours' WHERE id=$1", replacementJobID)
		must(err)
		waitReplacement := func(state string) jobs.Job {
			t.Helper()
			end := time.Now().Add(20 * time.Second)
			var observedJob jobs.Job
			for time.Now().Before(end) {
				var history []jobs.Job
				must(json.Unmarshal(read(destinationURL, setupSession, http.StatusOK), &history))
				for _, item := range history {
					if item.ID == replacementJobID {
						observedJob = item
						if item.Status == state {
							return item
						}
					}
				}
				time.Sleep(100 * time.Millisecond)
			}
			t.Fatalf("replacement did not reach %s: status=%s error=%s phase=%s calls=%d", state, observedJob.Status, observedJob.ErrorCode, observedJob.Phase, replacementCalls.Load())
			return jobs.Job{}
		}
		issues := waitReplacement("recovery_required")
		if issues.ErrorCode != "backup_restore_replacement_unconfirmed" {
			t.Fatalf("uncertain replacement did not retain its job: %+v", issues)
		}
		resume := "/api/v1/jobs/" + replacementJobID + "/resume-backup-replacement"
		postPath(resume, backupSession, map[string]any{}, true, http.StatusForbidden)
		postPath(destinationURL, setupSession, overwrite, true, http.StatusConflict)
		allowReplacement.Store(true)
		postPath(resume, setupSession, map[string]any{}, true, http.StatusAccepted)
		done := waitReplacement("completed")
		var receipt backup.RestoreReceipt
		must(json.Unmarshal(done.Result, &receipt))
		if done.ID == receipt.VMID || receipt.VMID != existingID || receipt.VMName != "Existing destination" {
			t.Fatalf("the replacement did not retain its target identity: %+v", receipt)
		}
	})
	t.Run("restore disk through management", func(t *testing.T) {
		var foreign []jobs.Job
		must(json.Unmarshal(read(diskRestoreURL, otherSession, http.StatusOK), &foreign))
		if len(foreign) != 0 {
			t.Fatalf("disk restore history crossed the organization boundary: %+v", foreign)
		}
		for until := time.Now().Add(15 * time.Second); ; {
			var history []jobs.Job
			must(json.Unmarshal(read(diskRestoreURL, backupSession, http.StatusOK), &history))
			completed := slices.IndexFunc(history, func(job jobs.Job) bool { return job.ID == diskRestoreID && job.Status == "completed" })
			failed := slices.IndexFunc(history, func(job jobs.Job) bool { return job.ID == missingDiskRestoreID && job.Status == "failed" })
			if completed >= 0 && failed >= 0 {
				var receipt backup.DiskRestoreReceipt
				must(json.Unmarshal(history[completed].Result, &receipt))
				if receipt.DiskID != dataDiskID || receipt.DiskName != backup.RestoredDiskName(diskRestoreID) ||
					receipt.StorageID != diskRestoreStorageID || receipt.StorageName != "ci-usb" || receipt.Directory != "/mnt/bbhyper-backup-volumes/ci-usb/"+backup.DiskRestoreDirectory ||
					receipt.VirtualBytes != 2<<30 || history[failed].ErrorCode != "backup_data_disk_missing" || diskRestoreCalls.Load() < 2 {
					t.Fatalf("disk restore receipt or behavior differs: %+v, %+v", receipt, history)
				}
				return
			}
			if time.Now().After(until) {
				t.Fatalf("disk restore jobs did not settle: %+v", history)
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	t.Run("restore disk from offsite through management", func(t *testing.T) {
		var history []jobs.Job
		must(json.Unmarshal(read(offsiteDiskRestoreURL, backupSession, http.StatusOK), &history))
		if len(history) != 0 {
			t.Fatalf("local history included an offsite operation: %+v", history)
		}
		must(json.Unmarshal(read(offsiteDiskRestoreURL+"?offsite=true", otherSession, http.StatusOK), &history))
		if len(history) != 0 {
			t.Fatalf("offsite history crossed the organization boundary: %+v", history)
		}
		for until := time.Now().Add(15 * time.Second); ; {
			must(json.Unmarshal(read(offsiteDiskRestoreURL+"?offsite=true", backupSession, http.StatusOK), &history))
			if len(history) == 1 && history[0].ID == offsiteDiskRestoreID && history[0].Status == "completed" {
				var receipt backup.DiskRestoreReceipt
				must(json.Unmarshal(history[0].Result, &receipt))
				if !receipt.Offsite || receipt.RepositoryID != sftpRepositoryID || receipt.PointID != pointID ||
					receipt.ManifestSHA256 != manifestDigest || receipt.DiskID != dataDiskID ||
					receipt.DiskName != backup.RestoredDiskName(offsiteDiskRestoreID) || receipt.VirtualBytes != 2<<30 {
					t.Fatalf("unexpected offsite disk restore receipt: %+v", receipt)
				}
				return
			}
			if time.Now().After(until) {
				t.Fatalf("offsite disk restore did not settle: %+v", history)
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	awaitCheck := func(id, status, appStatus, errorCode string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			var history []jobs.Job
			must(json.Unmarshal(read(checkURL, backupSession, http.StatusOK), &history))
			if len(history) > 0 && history[0].ID == id && history[0].Status == status {
				var report backup.RestoreReport
				must(json.Unmarshal(history[0].Result, &report))
				if report.ID != id || !report.RestoreTested || !report.CleanupCompleted ||
					report.ApplicationHealthStatus != appStatus || history[0].ErrorCode != errorCode {
					t.Fatalf("unexpected recovery check report: %+v, %+v", report, history[0])
				}
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("backup check did not reach %s: %+v", status, history)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	awaitCheck(checkID, "completed", "passed", "")
	postPath(checkURL, backupSession, check(appFailureID, "fail", 30), true, http.StatusAccepted)
	postPath(checkURL, backupSession, check(checkID, "pass", 30), true, http.StatusAccepted)
	awaitCheck(appFailureID, "failed", "failed", "backup_check_application_failed")
	must(json.Unmarshal(read(checkURL, otherSession, http.StatusOK), &hidden))
	if len(hidden) != 0 {
		t.Fatal("another organization received recovery check history")
	}
	must(json.Unmarshal(read(copyURL, otherSession, http.StatusOK), &hidden))
	if len(hidden) != 0 {
		t.Fatal("another organization received backup copy history")
	}
	var copies []jobs.Job
	must(json.Unmarshal(read(copyURL, backupSession, http.StatusOK), &copies))
	if len(copies) != 1 || copies[0].ID != copyID || copies[0].Status != "completed" {
		t.Fatalf("manual copy did not complete once: %+v", copies)
	}
	var copied backup.CopyReceipt
	must(json.Unmarshal(copies[0].Result, &copied))
	if copied.DestinationRepositoryID != copyRepositoryID || copied.StoredBytes != 512 {
		t.Fatalf("manual copy receipt did not bind the destination: %+v", copied)
	}

	scheduleInput.Revision, scheduleInput.Enabled = schedules[0].Revision, true
	mutate(http.MethodPut, scheduleURL, backupSession, scheduleInput, true, http.StatusOK)
	schedulerDone := make(chan struct{})
	go func() {
		defer close(schedulerDone)
		jobService.RunBackupCheckSchedules(worker, log, inventoryService.BackupCatalog)
	}()
	defer func() { stop(); <-schedulerDone }()
	deadline = time.Now().Add(12 * time.Second)
	for {
		must(json.Unmarshal(read(schedulesURL, backupSession, http.StatusOK), &schedules))
		if len(schedules) == 1 && schedules[0].LastJobStatus == "completed" {
			if schedules[0].LastJobID == checkID || schedules[0].LastJobID == appFailureID ||
				schedules[0].LastOutcome != "queued" || time.Until(schedules[0].NextRunAt) < 23*time.Hour {
				t.Fatalf("the scheduler did not create its own isolated check: %+v", schedules[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the scheduled job did not complete over mTLS: %+v", schedules)
		}
		time.Sleep(200 * time.Millisecond)
	}

	{
		sourcesURL := "/api/v1/hosts/" + host + "/snapshot-sources"
		read(sourcesURL, readOnlySession, http.StatusForbidden)
		var candidates []inventory.BackupVM
		must(json.Unmarshal(read(sourcesURL, otherSession, http.StatusOK), &candidates))
		if candidates == nil || len(candidates) != 0 {
			t.Fatalf("another organization could list snapshot sources: %+v", candidates)
		}
		must(json.Unmarshal(read(sourcesURL, backupSession, http.StatusOK), &candidates))
		if len(candidates) != 1 || candidates[0].ID != runningVMID || candidates[0].Name != "Running VM" || candidates[0].Revision != vmRevision {
			t.Fatalf("expected only the compatible snapshot source: %+v", candidates)
		}
		snapshotURL := "/api/v1/hosts/" + host + "/snapshot-plans"
		targetURL := snapshotURL + "/" + runningVMID
		settings := jobs.FilesystemSnapshotPlanInput{Enabled: true, Cron: "0 2 * * *", Keep: 3}
		read(snapshotURL, otherSession, http.StatusNotFound)
		mutate(http.MethodPut, targetURL, readOnlySession, settings, true, http.StatusForbidden)
		mutate(http.MethodPut, targetURL, backupSession, settings, false, http.StatusForbidden)
		var saved jobs.FilesystemSnapshotPlan
		must(json.Unmarshal(mutate(http.MethodPut, targetURL, backupSession, settings, true, http.StatusOK), &saved))
		_, err := db.Exec(ctx, "UPDATE filesystem_snapshot_plans SET next_run_at=now()-interval '1 minute' WHERE id=$1", saved.ID)
		must(err)
		scheduler, stopScheduler := context.WithCancel(worker)
		schedulerDone := make(chan struct{})
		go func() {
			defer close(schedulerDone)
			jobService.RunFilesystemSnapshotPlans(scheduler, log)
		}()
		defer func() { stopScheduler(); <-schedulerDone }()
		deadline := time.Now().Add(20 * time.Second)
		var generation string
		for {
			var plans []jobs.FilesystemSnapshotPlan
			must(json.Unmarshal(read(snapshotURL, backupSession, http.StatusOK), &plans))
			if len(plans) == 1 && plans[0].LastRunStatus == "completed" {
				completed := plans[0]
				if completed.ID != saved.ID || completed.VMName != "Running VM" || completed.LastJobID == "" || completed.LastSnapshotAt == nil || snapshotCalls.Load() != 2 {
					t.Fatalf("snapshot plan failed to report the host receipt: %+v, %d calls", completed, snapshotCalls.Load())
				}
				generation = completed.LastJobID
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("scheduled snapshot did not complete over mTLS: %+v", plans)
			}
			time.Sleep(200 * time.Millisecond)
		}

		restoreURL := "/api/v1/hosts/" + host + "/snapshot-generations/" + generation + "/restores"
		generationsURL := targetURL + "/generations"
		read(generationsURL, otherSession, http.StatusNotFound)
		read(generationsURL, readOnlySession, http.StatusForbidden)
		var available jobs.FilesystemSnapshotGenerations
		must(json.Unmarshal(read(generationsURL, backupSession, http.StatusOK), &available))
		if available.SourceState != "running" || !available.RestoreCapable || available.SourceRevision != vmRevision ||
			len(available.Generations) != 1 || available.Generations[0].ID != generation || available.Generations[0].Name != "bbh-"+generation ||
			available.Generations[0].FinishedAt.IsZero() {
			t.Fatalf("catalog exposed generations without a management receipt: %+v", available)
		}
		restoreInput := jobs.FilesystemSnapshotRestoreInput{ID: compute.NewID(), SourceRevision: vmRevision, Name: "Snapshot restore fixture"}
		read(restoreURL, otherSession, http.StatusNotFound)
		mutate(http.MethodPost, restoreURL, otherSession, restoreInput, true, http.StatusNotFound)
		mutate(http.MethodPost, restoreURL, readOnlySession, restoreInput, true, http.StatusForbidden)
		mutate(http.MethodPost, restoreURL, backupSession, restoreInput, false, http.StatusForbidden)
		if result := mutate(http.MethodPost, restoreURL, backupSession, restoreInput, true, http.StatusConflict); !bytes.Contains(result, []byte("snapshot_restore_source_running")) {
			t.Fatalf("running source was not rejected: %s", result)
		}
		pausedSettings := saved.FilesystemSnapshotPlanInput
		pausedSettings.Enabled = false
		mutate(http.MethodPut, targetURL, backupSession, pausedSettings, true, http.StatusOK)
		changeSource := func(stopped bool) {
			t.Helper()
			snapshotSourceStopped.Store(stopped)
			must(inventoryService.Refresh(ctx, owner, host))
		}
		changeSource(true)
		must(json.Unmarshal(read(generationsURL, backupSession, http.StatusOK), &available))
		if available.SourceState != "stopped" || len(available.Generations) != 1 {
			t.Fatalf("catalog did not refresh the source power state: %+v", available)
		}
		stale := restoreInput
		stale.SourceRevision = strings.Repeat("f", 64)
		if result := mutate(http.MethodPost, restoreURL, backupSession, stale, true, http.StatusConflict); !bytes.Contains(result, []byte("snapshot_restore_source_changed")) {
			t.Fatalf("a stale revision was not rejected: %s", result)
		}
		blocked := restoreInput
		blocked.ReplaceVMID = runningVMID
		blocked.ConfirmName = blocked.Name
		mutate(http.MethodPost, restoreURL, backupSession, blocked, true, http.StatusForbidden)
		var restoreJob jobs.Job
		must(json.Unmarshal(mutate(http.MethodPost, restoreURL, backupSession, restoreInput, true, http.StatusAccepted), &restoreJob))
		if restoreJob.ID != restoreInput.ID || restoreJob.Kind != jobs.FilesystemSnapshotRestore {
			t.Fatalf("restore queued the incorrect job: %+v", restoreJob)
		}
		var tracked []jobs.Job
		must(json.Unmarshal(read(restoreURL+"?jobId="+restoreJob.ID, backupSession, http.StatusOK), &tracked))
		if len(tracked) != 1 || tracked[0].ID != restoreJob.ID {
			t.Fatal("restore not found by id")
		}
		must(json.Unmarshal(read(restoreURL+"?jobId="+compute.NewID(), backupSession, http.StatusOK), &tracked))
		if len(tracked) != 0 {
			t.Fatal("unrelated restore returned for unknown job")
		}
		mutate(http.MethodPost, restoreURL, backupSession, restoreInput, true, http.StatusAccepted)
		changed := restoreInput
		changed.Name += " changed"
		mutate(http.MethodPost, restoreURL, backupSession, changed, true, http.StatusConflict)
		deadline = time.Now().Add(20 * time.Second)
		observedRestore := false
		for {
			var history []jobs.Job
			must(json.Unmarshal(read(restoreURL, backupSession, http.StatusOK), &history))
			if len(history) == 1 && history[0].Status == "queued" && history[0].Progress != nil && !observedRestore {
				p := history[0].Progress.SnapshotRestoreProgress
				if p == nil || p.Stage != "copy" || p.Percent == nil || *p.Percent != 42 {
					t.Fatalf("restore stage lost: %+v", p)
				}
				count, err := jobService.Counts(ctx, organization)
				must(err)
				active, err := jobService.History(ctx, organization, "", "active")
				must(err)
				if count.Active < 1 || len(active.Jobs) == 0 || active.Jobs[0].ID != restoreInput.ID {
					t.Fatalf("missing active restore between polls: %+v %+v", count, active)
				}
				observedRestore = true
			}
			if len(history) == 1 && history[0].Status == "completed" {
				var receipt compute.FilesystemSnapshotRestoreReceipt
				must(json.Unmarshal(history[0].Result, &receipt))
				if !observedRestore || receipt.VMID != restoreJob.ID || receipt.GenerationID != generation || receipt.SourceVMID != runningVMID || snapshotRestoreCalls.Load() != 3 {
					t.Fatalf("restore did not reconcile the bound receipt: %+v, %d calls", receipt, snapshotRestoreCalls.Load())
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("snapshot restore did not complete over mTLS: %+v", history)
			}
			time.Sleep(200 * time.Millisecond)
		}
		changeSource(false)
	}

	plansURL := "/api/v1/hosts/" + host + "/backup-plans"
	planURL := catalogURL + "/" + repositoryID + "/backup-plans/"
	// This test makes each run due explicitly. Keep the regular run outside the test window.
	regularRun := time.Now().UTC().Add(24 * time.Hour)
	planInput := jobs.BackupPlanInput{Enabled: true, Cron: regularRun.Format("4 15 2 1") + " *", CopyRepositoryID: copyRepositoryID,
		RestoreCheck: &scheduleInput.RestoreCheckSettings}
	read(plansURL, otherSession, http.StatusNotFound)
	mutate(http.MethodPut, planURL+vmID, readOnlySession, planInput, true, http.StatusForbidden)
	mutate(http.MethodPut, planURL+vmID, backupSession, planInput, false, http.StatusForbidden)
	mutate(http.MethodPut, planURL+vmID, otherSession, planInput, true, http.StatusNotFound)
	bad := planInput
	bad.Cron = "0 0 30 FEB *"
	mutate(http.MethodPut, planURL+vmID, backupSession, bad, true, http.StatusBadRequest)
	var plan jobs.BackupPlan
	must(json.Unmarshal(mutate(http.MethodPut, planURL+vmID, backupSession, planInput, true, http.StatusOK), &plan))
	mutate(http.MethodPut, planURL+vmID, backupSession, planInput, true, http.StatusConflict)
	activeVMPlan := plan
	must(json.Unmarshal(mutate(http.MethodPut, planURL+runningVMID, backupSession, planInput, true, http.StatusOK), &activeVMPlan))
	forceDue := func(id string) {
		_, err := db.Exec(ctx, "UPDATE backup_plans SET next_run_at=now()-interval '1 minute' WHERE id=$1", id)
		must(err)
	}
	_, err = db.Exec(ctx, "UPDATE backup_plans SET copy_repository_ids=NULL WHERE id=$1", plan.ID)
	must(err)
	forceDue(plan.ID)
	forceDue(activeVMPlan.ID)
	planWorker, stopPlans := context.WithCancel(worker)
	planDone := make(chan struct{})
	go func() {
		defer close(planDone)
		jobService.RunBackupPlans(planWorker, log)
	}()
	defer func() { stopPlans(); <-planDone }()
	awaitPlan := func(id, status, step, failure string) jobs.BackupPlan {
		t.Helper()
		deadline := time.Now().Add(35 * time.Second)
		for {
			var plans []jobs.BackupPlan
			must(json.Unmarshal(read(plansURL, backupSession, http.StatusOK), &plans))
			for _, candidate := range plans {
				if candidate.ID == id && candidate.LastRunStatus == status && candidate.LastRunStep == step &&
					(candidate.LastRunError == failure || (status == "" && candidate.LastOutcome == failure)) {
					return candidate
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected backup plan %s/%s/%s: %+v", status, step, failure, plans)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	awaitPlan(activeVMPlan.ID, "", "", "backup_plan_vm_active")
	completed := awaitPlan(plan.ID, "completed", "check", "")
	if completed.LastBackupAt == nil || !completed.NextRunAt.After(*completed.LastBackupAt) || completed.CopyRepositoryID != copyRepositoryID ||
		len(completed.LastCopies) != 1 || completed.LastCopies[0].RepositoryID != copyRepositoryID ||
		completed.LastCopies[0].Status != "completed" || completed.LastCopies[0].JobID == "" {
		t.Fatalf("backup plan did not report its last backup and next run: %+v", completed)
	}
	beforeFailure := checkCalls.Load()
	beforeCopy := copyCalls.Load()
	failPlanVerification.Store(true)
	forceDue(plan.ID)
	failed := awaitPlan(plan.ID, "failed", "verify", "backup_catalog_integrity")
	if failed.LastBackupAt == nil || checkCalls.Load() != beforeFailure || copyCalls.Load() != beforeCopy {
		t.Fatalf("a failed verification started a copy or recovery check: %+v", failed)
	}
	failPlanVerification.Store(false)
	failPlanCopy.Store(true)
	forceDue(plan.ID)
	failed = awaitPlan(plan.ID, "failed", "copy", "backup_copy_failed")
	if checkCalls.Load() != beforeFailure {
		t.Fatalf("a failed copy started a recovery check: %+v", failed)
	}
	var runs, copiesCreated, restoreChecks int
	must(db.QueryRow(ctx, "SELECT count(*),count(copy_job_id),count(check_job_id) FROM backup_plan_runs WHERE plan_id=$1", plan.ID).
		Scan(&runs, &copiesCreated, &restoreChecks))
	if runs != 3 || copiesCreated != 2 || restoreChecks != 1 {
		t.Fatalf("unexpected number of backup runs, copies or checks: %d %d %d", runs, copiesCreated, restoreChecks)
	}
	planInput.Enabled, planInput.Revision = false, failed.Revision
	var paused jobs.BackupPlan
	must(json.Unmarshal(mutate(http.MethodPut, planURL+vmID, backupSession, planInput, true, http.StatusOK), &paused))
	mutate(http.MethodPut, planURL+vmID, backupSession, planInput, true, http.StatusConflict)

	multi := jobs.BackupPlanInput{Enabled: true, Revision: paused.Revision, Cron: planInput.Cron,
		CopyRepositoryIDs: []string{copyRepositoryID, sftpRepositoryID, nfsRepositoryID},
		RestoreCheck:      planInput.RestoreCheck, RestoreCheckRepositoryID: sftpRepositoryID}
	badTargets := multi
	badTargets.CopyRepositoryID = copyRepositoryID
	mutate(http.MethodPut, planURL+vmID, backupSession, badTargets, true, http.StatusBadRequest)
	badTargets = multi
	badTargets.CopyRepositoryIDs = []string{copyRepositoryID, copyRepositoryID}
	mutate(http.MethodPut, planURL+vmID, backupSession, badTargets, true, http.StatusBadRequest)
	badTargets.CopyRepositoryIDs = []string{repositoryID}
	mutate(http.MethodPut, planURL+vmID, backupSession, badTargets, true, http.StatusBadRequest)
	badTargets = multi
	badTargets.RestoreCheckRepositoryID = compute.NewID()
	mutate(http.MethodPut, planURL+vmID, backupSession, badTargets, true, http.StatusBadRequest)

	var saved jobs.BackupPlan
	must(json.Unmarshal(mutate(http.MethodPut, planURL+vmID, backupSession, multi, true, http.StatusOK), &saved))
	if saved.CopyRepositoryID != "" || !slices.Equal(saved.CopyRepositoryIDs, multi.CopyRepositoryIDs) ||
		saved.RestoreCheckRepositoryID != sftpRepositoryID {
		t.Fatalf("the plan did not preserve ordered destinations and the check repository: %+v", saved)
	}
	planInput.Revision = saved.Revision
	mutate(http.MethodPut, planURL+vmID, backupSession, planInput, true, http.StatusConflict)

	failPlanCopy.Store(false)
	planCheckTarget.Store(&sftpRepositoryID)
	pendingPlanCopyTarget.Store(&sftpRepositoryID)
	forceDue(plan.ID)
	deadline = time.Now().Add(35 * time.Second)
	var heldCopy string
	for {
		var current []jobs.BackupPlan
		must(json.Unmarshal(read(plansURL, backupSession, http.StatusOK), &current))
		for _, candidate := range current {
			if candidate.ID == plan.ID && len(candidate.LastCopies) == 3 && candidate.LastCopies[0].Status == "completed" &&
				candidate.LastCopies[1].JobID != "" && candidate.LastCopies[2].Status == "waiting" {
				heldCopy = candidate.LastCopies[1].JobID
			}
		}
		if heldCopy != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the second copy did not wait for confirmation: %+v", current)
		}
		time.Sleep(200 * time.Millisecond)
	}
	stopPlans()
	<-planDone
	nextPlan := multi
	nextPlan.Revision = saved.Revision
	nextPlan.CopyRepositoryIDs = []string{nfsRepositoryID}
	nextPlan.RestoreCheckRepositoryID = nfsRepositoryID
	var edited jobs.BackupPlan
	must(json.Unmarshal(mutate(http.MethodPut, planURL+vmID, backupSession, nextPlan, true, http.StatusOK), &edited))
	pendingPlanCopyTarget.Store(nil)

	resumedPlans, stopResumedPlans := context.WithCancel(worker)
	resumedDone := make(chan struct{})
	go func() {
		defer close(resumedDone)
		jobService.RunBackupPlans(resumedPlans, log)
	}()
	defer func() { stopResumedPlans(); <-resumedDone }()
	parallel, stopParallel := context.WithCancel(resumedPlans)
	parallelDone := make(chan struct{})
	go func() {
		defer close(parallelDone)
		jobService.RunBackupPlans(parallel, log)
	}()
	defer func() { stopParallel(); <-parallelDone }()

	completed = awaitPlan(plan.ID, "completed", "check", "")
	if len(completed.LastCopies) != 3 || completed.LastCopies[1].JobID != heldCopy ||
		!slices.Equal(completed.CopyRepositoryIDs, nextPlan.CopyRepositoryIDs) {
		t.Fatalf("the run did not resume its original destinations after a plan edit: %+v", completed)
	}
	distinctJobs := make(map[string]bool)
	for position, copy := range completed.LastCopies {
		if copy.RepositoryID != multi.CopyRepositoryIDs[position] || copy.JobID == "" || copy.Status != "completed" || distinctJobs[copy.JobID] {
			t.Fatalf("unexpected destination result at position %d: %+v", position+1, copy)
		}
		distinctJobs[copy.JobID] = true
	}
	var recentCheckTarget string
	must(db.QueryRow(ctx, `SELECT j.request->>'repositoryId' FROM backup_plan_runs r
		JOIN jobs j ON j.id=r.check_job_id WHERE r.plan_id=$1 ORDER BY r.created_at DESC LIMIT 1`,
		plan.ID).Scan(&recentCheckTarget))
	if recentCheckTarget != sftpRepositoryID {
		t.Fatalf("the restore check used a different target: %s", recentCheckTarget)
	}

	multi.Revision = edited.Revision
	mutate(http.MethodPut, planURL+vmID, backupSession, multi, true, http.StatusOK)
	beforeFailure = checkCalls.Load()
	failPlanCopyTarget.Store(&sftpRepositoryID)
	forceDue(plan.ID)
	failed = awaitPlan(plan.ID, "failed", "copy", "backup_copy_failed")
	if len(failed.LastCopies) != 3 || failed.LastCopies[0].Status != "completed" ||
		failed.LastCopies[1].Status != "failed" || failed.LastCopies[1].ErrorCode != "backup_copy_failed" ||
		failed.LastCopies[2].Status != "skipped" || failed.LastCopies[2].JobID != "" || checkCalls.Load() != beforeFailure {
		t.Fatalf("the failed middle destination did not stop the rest of the sequence: %+v", failed)
	}
}

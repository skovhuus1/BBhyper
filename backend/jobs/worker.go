package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/media"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/container-engine"
)

const maxAttempts = 3

func (s *Service) Run(ctx context.Context, log *slog.Logger, kinds ...string) {
	var workers sync.WaitGroup
	defer workers.Wait()
	ready := make(map[string]chan struct{}, len(kinds))
	for _, kind := range kinds {
		if _, present := ready[kind]; present {
			continue
		}
		workersPerKind := 1
		if kind == CheckReplicaNetwork {
			workersPerKind = 4
		}
		wake := make(chan struct{}, workersPerKind)
		ready[kind] = wake
		for range workersPerKind {
			workers.Go(func() { s.runKind(ctx, log, kind, wake) })
		}
	}
	if len(ready) == 0 {
		return
	}
	if _, ok := ready[BootUpdate]; ok {
		workers.Go(func() { s.runRollouts(ctx, log) })
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		poll, cancel := context.WithTimeout(ctx, 5*time.Second)
		pending, err := s.readyKinds(poll, kinds)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Error("find ready job kinds", "error", err.Error())
		}
		for _, kind := range pending {
			select {
			case ready[kind] <- struct{}{}:
			default:
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) readyKinds(ctx context.Context, kinds []string) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT DISTINCT kind FROM jobs
		WHERE kind=ANY($2::text[]) AND status IN ('queued','retrying','running') AND (
			((status='retrying' OR (status='queued' AND attempts<$1)) AND available_at<=now()) OR
			(status='running' AND lease_until<=now()))`, maxAttempts, kinds)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s *Service) runKind(ctx context.Context, log *slog.Logger, kind string, wake <-chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
		s.drainKind(ctx, log, kind)
	}
}

func (s *Service) drainKind(ctx context.Context, log *slog.Logger, kind string) {
	for ctx.Err() == nil {
		job, lease, err := s.claim(ctx, kind)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return
		case err != nil:
			if ctx.Err() == nil {
				log.Error("claim job", "kind", kind, "error", err.Error())
			}
			return
		default:
			if err := s.execute(ctx, job, lease); err != nil && ctx.Err() == nil {
				log.Error("record job", "job", job.ID, "error", err.Error())
			}
		}
	}
}

func (s *Service) claim(ctx context.Context, kind string) (Job, string, error) {
	var job Job
	var lease string
	var empty bool
	leaseDuration := time.Minute
	if kind == ChangeLocalDatastore {
		leaseDuration = agent.LocalDatastoreTimeout + time.Minute
	}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `WITH expired AS (
			UPDATE jobs SET status='recovery_required',error_code=$3,
				finished_at=now(),lease_token=NULL,lease_until=NULL
			WHERE kind=$2 AND attempts>=$1 AND ((status='running' AND lease_until<=now())
				OR (status='retrying' AND available_at<=now()))
			RETURNING id
		)
		INSERT INTO job_events (job_id,status,detail)
		SELECT id,'recovery_required',$3 FROM expired`, maxAttempts, kind, unknownResult(kind))
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `WITH candidate AS (
			SELECT id AS candidate_id FROM jobs
			WHERE kind=$2 AND attempts<$1 AND (
				(status IN ('queued','retrying') AND available_at<=now()) OR
				(status='running' AND lease_until<=now()))
			ORDER BY available_at,id LIMIT 1 FOR UPDATE SKIP LOCKED
		)
		UPDATE jobs SET status='running',attempts=attempts+1,started_at=COALESCE(started_at,now()),
			lease_token=gen_random_uuid(),lease_until=now()+$3::integer*interval '1 second'
		FROM candidate WHERE jobs.id=candidate.candidate_id RETURNING `+columns+`,lease_token::text`,
			maxAttempts, kind, int(leaseDuration/time.Second)).Scan(append(job.destinations(), &lease)...)
		if errors.Is(err, pgx.ErrNoRows) {
			empty = true
			return nil
		}
		if err != nil {
			return err
		}
		if job.InstallationDeadline == nil && job.Phase != containerOnHost &&
			job.Phase != vmImportOnHost && job.Phase != vmImportTransfer && job.Phase != vmExportOnHost && job.Phase != storageMoveOnHost &&
			job.Phase != localReplicationOnHost && job.Phase != peerReplicationCapture && job.Phase != peerReplicationTransfer &&
			job.Phase != backupVerifyOnHost && job.Phase != backupCreateOnHost && job.Phase != backupRestoreOnHost &&
			job.Phase != backupCheckOnHost && job.Phase != backupCopyOnHost && job.Phase != backupFilePrepareOnHost && job.Phase != hostRestartWaiting &&
			job.Phase != filesystemSnapshotOnHost && job.Phase != filesystemRestoreOnHost {
			return event(ctx, tx, job.ID, "running", "")
		}
		return nil
	})
	if err == nil && empty {
		return Job{}, "", pgx.ErrNoRows
	}
	return job, lease, err
}

func (s *Service) execute(ctx context.Context, job Job, lease string) error {
	result, err := s.perform(ctx, job, lease)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	record, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	var pending ubuntuPending
	if errors.As(err, &pending) {
		return s.deferUbuntu(record, job, lease, pending.phase)
	}
	var pendingTunnel vxlanPending
	if errors.As(err, &pendingTunnel) {
		return s.deferVXLAN(record, job, lease, pendingTunnel.phase)
	}
	var pendingContainer containerPending
	if errors.As(err, &pendingContainer) {
		return s.deferContainer(record, job, lease)
	}
	var pendingHostJob hostJobPending
	if errors.As(err, &pendingHostJob) {
		return s.deferHostJob(record, job, lease, pendingHostJob.phase)
	}
	var moveWaiting storageMoveWait
	if errors.As(err, &moveWaiting) {
		return s.pauseStorageMove(record, job, lease, moveWaiting)
	}
	var pendingScrub zfsScrubPending
	if errors.As(err, &pendingScrub) {
		return s.deferZFSScrub(record, job, lease, pendingScrub.status)
	}
	status, reason := "completed", ""
	allowBusyRetry := false
	if errors.Is(err, errStorageMoveCanceled) {
		status = "canceled"
		result = nil
	} else if err != nil {
		var retry bool
		reason, retry = failure(job.Kind, err)
		status = "failed"
		allowBusyRetry = reason == "host_busy" && (mediaJob(job.Kind) || job.Kind == FinishInstallation || job.Kind == DeleteISO ||
			((job.Kind == PowerVM || job.Kind == EditVM || job.Kind == DeleteVM || job.Kind == ResizeVMDisk || job.Kind == SetVMDiskLimits) &&
				time.Since(job.CreatedAt) < 2*time.Minute))
		if job.Kind == ChangeLocalDatastore && reason == "local_datastore_format_review" {
			status = "recovery_required"
		} else if job.Kind == ChangeContainer && (reason == container.JobUnknown ||
			((job.Phase == containerOnHost || job.Attempts > 1) && unconfirmedContainerHost(reason))) {
			status = "recovery_required"
			reason = container.JobUnknown
		} else if (job.Kind == CheckBackup && reason == "backup_check_unknown") || (job.Kind == CopyBackup && reason == "backup_copy_unknown") ||
			((job.Kind == CheckReplicaRestore || job.Kind == CheckReplicaNetwork) && reason == replicaExerciseUnknown) ||
			(job.Kind == ReplicateLocalDisk && reason == compute.LocalReplicationUnknown) ||
			(job.Kind == ReplicatePeerDisk && reason == peerReplicationUnconfirmed) ||
			(job.Kind == RetainBackups && reason == "backup_retention_unknown") ||
			(job.Kind == FilesystemSnapshot && reason == filesystemSnapshotUnconfirmed) ||
			(job.Kind == FilesystemSnapshotRestore && reason == filesystemRestoreUnconfirmed) ||
			(job.Kind == RestoreBackup && reason == backupReplacementUnconfirmed) ||
			(job.Kind == RestartHost && reason == "host_restart_unconfirmed") ||
			(job.Kind == CreateSharedPortGroup && reason == sharedPortGroupConflict) {
			status = "recovery_required"
		} else if retry && (job.Attempts < maxAttempts || allowBusyRetry) {
			status = "retrying"
		} else if retry {
			status = "recovery_required"
			if job.Kind == FilesystemSnapshotRestore {
				reason = filesystemRestoreUnconfirmed
			}
		}
	}
	return pgx.BeginFunc(record, s.db, func(tx pgx.Tx) error {
		// An uncertain quorum RPC leaves a 45-second Raft lock. Recover
		// after that window so the next attempt can inspect durable state.
		change, err := tx.Exec(record, `UPDATE jobs SET status=$3,error_code=$4,
			result=CASE WHEN kind IN ('storage.zfs.scrub','network.portgroup.create-shared','vm.storage.replicate-peer')
				AND ($5::jsonb IS NULL OR $5='null'::jsonb) THEN result ELSE $5 END,
			available_at=now()+CASE WHEN kind='cluster.quorum.membership' THEN interval '50 seconds'
				ELSE make_interval(secs => attempts*3) END,
			attempts=CASE WHEN $6 THEN greatest(attempts-1,0) ELSE attempts END,
			finished_at=CASE WHEN $3='retrying' THEN NULL ELSE now() END,lease_token=NULL,lease_until=NULL
			WHERE id=$1 AND lease_token=$2 AND status='running'`, job.ID, lease, status, reason, result, allowBusyRetry)
		if err != nil || change.RowsAffected() == 0 {
			return err
		}
		if status == "completed" && job.Kind == MoveVMStorage {
			if err := recordStorageMoveCutover(record, tx, job.ID); err != nil {
				return err
			}
		}
		ubuntuVerified := status == "completed" && job.Kind == CreateVMWithMedia && job.InstallationDeadline != nil
		if ubuntuVerified {
			if err := event(record, tx, job.ID, "ubuntu_verified", ""); err != nil {
				return err
			}
		}
		if err := event(record, tx, job.ID, status, reason); err != nil {
			return err
		}
		if job.Kind == ProvisionQuorumMember && (status == "completed" || status == "failed") {
			_, err := tx.Exec(record, "UPDATE quorum_provision_credentials SET ciphertext=NULL WHERE job_id=$1", job.ID)
			return err
		}
		if job.Kind == ChangeVXLAN && (status == "completed" || status == "failed") {
			if _, err := tx.Exec(record, "DELETE FROM vxlan_endpoint_reservations WHERE job_id=$1", job.ID); err != nil {
				return err
			}
		}
		if status == "completed" && job.Kind == FinishInstallation {
			return queueISOCleanup(record, tx, job)
		}
		if ubuntuVerified {
			return queueUbuntuISOCleanup(record, tx, job)
		}
		if deleted, ok := result.(agent.VMDeleteResult); status == "completed" && job.Kind == DeleteVM && ok {
			return completeVMDeletion(record, tx, job, deleted)
		}
		if job.Kind == ChangeContainer && (status == "completed" || status == "failed") {
			return completeContainer(record, tx, job, status, result)
		}
		return nil
	})
}

func (s *Service) perform(ctx context.Context, job Job, lease string) (any, error) {
	if job.Kind == ChangeZFSDataset {
		return s.runZFSChange(ctx, job)
	}
	if job.Kind == ChangeMultipath {
		return s.runMultipathChange(ctx, job)
	}
	if job.Kind == ScrubZFS {
		return s.runZFSScrub(ctx, job)
	}
	if job.Kind == CreateZFSPool {
		return s.runZFSPoolCreation(ctx, job)
	}
	if job.Kind == ChangeLocalDatastore {
		return s.runLocalDatastoreChange(ctx, job)
	}
	if job.Kind == ImportVM {
		return s.runVMImport(ctx, job)
	}
	if job.Kind == ExportVM {
		return s.runVMExport(ctx, job)
	}
	if job.Kind == MoveVMStorage {
		return s.runVMStorageMove(ctx, job)
	}
	if job.Kind == ReplicateLocalDisk {
		return s.runLocalReplication(ctx, job)
	}
	if job.Kind == ReplicatePeerDisk {
		result, err := s.runPeerReplication(ctx, job, lease)
		if err != nil {
			return nil, err
		}
		return result, nil
	}
	if job.Kind == VerifyBackup {
		return s.runBackupVerification(ctx, job)
	}
	if job.Kind == RetainBackups {
		return s.runBackupRetention(ctx, job)
	}
	if job.Kind == CreateBackup {
		return s.runBackupCreation(ctx, job)
	}
	if job.Kind == FilesystemSnapshot {
		return s.runFilesystemSnapshot(ctx, job)
	}
	if job.Kind == FilesystemSnapshotRestore {
		return s.runFilesystemSnapshotRestore(ctx, job, lease)
	}
	if job.Kind == RestoreBackup {
		return s.runBackupRestore(ctx, job, lease)
	}
	if job.Kind == RestoreBackupDisk {
		return s.runBackupDiskRestore(ctx, job)
	}
	if job.Kind == PrepareBackupFiles {
		return s.runBackupFilePreparation(ctx, job)
	}
	if job.Kind == CheckBackup {
		return s.runBackupCheck(ctx, job)
	}
	if job.Kind == CheckReplicaRestore {
		return s.runReplicaExercise(ctx, job)
	}
	if job.Kind == CheckReplicaNetwork {
		return s.runReplicaNetworkExercise(ctx, job, lease)
	}
	if job.Kind == CopyBackup {
		return s.runBackupCopy(ctx, job)
	}
	if job.Kind == DeleteISO {
		return s.runDeleteISO(ctx, job)
	}
	if job.Kind == DownloadUpdate {
		return s.runUpdateDownload(ctx, job, lease)
	}
	if job.Kind == DeliverUpdate {
		return s.runUpdateDelivery(ctx, job, lease)
	}
	if job.Kind == PlanUpdate || job.Kind == PrepareUpdate {
		return s.runUpdatePlan(ctx, job, lease)
	}
	if job.Kind == BootUpdate {
		return s.runBootUpdate(ctx, job, lease)
	}
	if job.Kind == RestartHost {
		return s.runHostRestart(ctx, job, lease)
	}
	if job.Kind == ChangeQuorumMembership {
		return s.runQuorumMembership(ctx, job)
	}
	if job.Kind == ProvisionQuorumMember {
		return s.runQuorumProvision(ctx, job, lease)
	}
	if mediaJob(job.Kind) {
		work, cancel := context.WithTimeout(ctx, 12*time.Hour+30*time.Second)
		defer cancel()
		if job.Kind == CreateVMWithMedia {
			result, err := s.createVMWithMedia(work, job, lease)
			if err != nil {
				return nil, err
			}
			return result, nil
		}
		result, err := s.importISO(work, job, lease)
		if err != nil {
			return nil, err
		}
		return result, nil
	}
	if job.Kind == FinishInstallation {
		var request FinishInstallationRequest
		if err := json.Unmarshal(job.Request, &request); err != nil {
			return nil, err
		}
		work, cancel := context.WithTimeout(ctx, 48*time.Second)
		defer cancel()
		result, err := s.finishInstallation(work, job.OrganizationID, job.HostID, request.VMID,
			agent.FinishInstallationInput{ISOAttachment: request.Media, KeepISO: request.KeepISO})
		if err != nil {
			return nil, err
		}
		return result, nil
	}
	if portGroupJob(job.Kind) {
		return s.changePortGroup(ctx, job)
	}
	if job.Kind == ChangeGuestUplink {
		return s.changeGuestUplink(ctx, job)
	}
	if job.Kind == CreateSharedPortGroup {
		return s.createSharedPortGroup(ctx, job)
	}
	if job.Kind == ChangeVXLAN {
		return s.changeVXLAN(ctx, job)
	}
	if job.Kind == PowerVM {
		var input PowerRequest
		if err := json.Unmarshal(job.Request, &input); err != nil {
			return nil, err
		}
		return s.runPower(ctx, job, lease, input)
	}
	if job.Kind == EditVM {
		var input VMEditRequest
		if err := json.Unmarshal(job.Request, &input); err != nil {
			return nil, err
		}
		return s.runEditVM(ctx, job, input)
	}
	if job.Kind == ResizeVMDisk {
		var input DiskResizeRequest
		if err := json.Unmarshal(job.Request, &input); err != nil {
			return nil, err
		}
		return s.runDiskResize(ctx, job, input)
	}
	if job.Kind == SetVMDiskLimits {
		var input DiskLimitsRequest
		if err := json.Unmarshal(job.Request, &input); err != nil {
			return nil, err
		}
		return s.runDiskLimits(ctx, job, input)
	}
	if job.Kind == DeleteVM {
		var input VMDeleteRequest
		if err := json.Unmarshal(job.Request, &input); err != nil {
			return nil, err
		}
		return s.runDeleteVM(ctx, job, input)
	}
	if job.Kind == ChangeContainer {
		return s.runContainer(ctx, job)
	}
	var request agent.VMRequest
	if err := json.Unmarshal(job.Request, &request); err != nil {
		return nil, err
	}
	result, err := s.provisionVM(ctx, job, request)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func mediaJob(kind string) bool { return kind == DownloadISO || kind == CreateVMWithMedia }

func (s *Service) provisionVM(ctx context.Context, job Job, request agent.VMRequest) (agent.VMResult, error) {
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	result, err := s.createVM(work, job.OrganizationID, job.HostID, job.ID, request)
	if err != nil {
		return agent.VMResult{}, err
	}
	if request.Start && result.State != "running" && result.State != "suspended" &&
		(request.UbuntuProfile == nil || result.State != "starting") {
		return agent.VMResult{}, agent.VMError{Code: "vm_result_unknown"}
	}
	return result, nil
}

func unknownResult(kind string) string {
	if kind == DeleteISO {
		return "iso_delete_unconfirmed"
	}
	if kind == ProvisionQuorumMember {
		return "quorum_provision_unconfirmed"
	}
	if kind == ChangeQuorumMembership {
		return "quorum_membership_unconfirmed"
	}
	if kind == ImportVM {
		return "vm_import_unknown"
	}
	if kind == ExportVM {
		return "vm_export_unknown"
	}
	if kind == MoveVMStorage {
		return "vm_storage_move_unknown"
	}
	if kind == VerifyBackup {
		return "backup_verify_unknown"
	}
	if kind == RetainBackups {
		return "backup_retention_unknown"
	}
	if kind == CreateBackup {
		return "backup_create_unknown"
	}
	if kind == FilesystemSnapshot {
		return filesystemSnapshotUnconfirmed
	}
	if kind == FilesystemSnapshotRestore {
		return filesystemRestoreUnconfirmed
	}
	if kind == RestoreBackup || kind == RestoreBackupDisk {
		return "backup_restore_unknown"
	}
	if kind == PrepareBackupFiles {
		return "backup_file_preparation_unknown"
	}
	if kind == CheckBackup {
		return "backup_check_unknown"
	}
	if kind == CheckReplicaRestore || kind == CheckReplicaNetwork {
		return replicaExerciseUnknown
	}
	if kind == CopyBackup {
		return "backup_copy_unknown"
	}
	if kind == ReplicateLocalDisk {
		return compute.LocalReplicationUnknown
	}
	if kind == ReplicatePeerDisk {
		return peerReplicationUnconfirmed
	}
	if kind == DownloadUpdate {
		return "update_download_interrupted"
	}
	if kind == DeliverUpdate {
		return "update_delivery_interrupted"
	}
	if kind == PlanUpdate || kind == PrepareUpdate {
		return "update_plan_interrupted"
	}
	if kind == BootUpdate {
		return "update_boot_interrupted"
	}
	if kind == RestartHost {
		return "host_restart_unconfirmed"
	}
	if kind == DownloadISO {
		return "iso_transfer_interrupted"
	}
	if portGroupJob(kind) {
		return "network_apply_unconfirmed"
	}
	if kind == ChangeGuestUplink {
		return "uplink_unconfirmed"
	}
	if kind == CreateSharedPortGroup {
		return sharedPortGroupUnconfirmed
	}
	if kind == ChangeVXLAN {
		return "vxlan_apply_unconfirmed"
	}
	if kind == PowerVM {
		return "vm_power_unknown"
	}
	if kind == EditVM {
		return "vm_edit_unknown"
	}
	if kind == ResizeVMDisk {
		return "vm_disk_resize_unknown"
	}
	if kind == SetVMDiskLimits {
		return "vm_disk_limits_unknown"
	}
	if kind == ChangeZFSDataset {
		return "zfs_change_unconfirmed"
	}
	if kind == ChangeMultipath {
		return "multipath_unconfirmed"
	}
	if kind == ScrubZFS {
		return "zfs_scrub_unconfirmed"
	}
	if kind == CreateZFSPool {
		return "zfs_pool_create_unconfirmed"
	}
	if kind == ChangeLocalDatastore {
		return "local_datastore_unconfirmed"
	}
	if kind == DeleteVM {
		return "vm_delete_unknown"
	}
	if kind == ChangeContainer {
		return container.JobUnknown
	}
	return "vm_result_unknown"
}

func failure(kind string, err error) (code string, retry bool) {
	if kind == ProvisionQuorumMember {
		return quorumProvisionFailure(err)
	}
	if kind == ChangeQuorumMembership {
		return quorumMembershipFailure(err)
	}
	if kind == RestartHost {
		return hostRestartFailure(err)
	}
	if kind == DownloadUpdate {
		return updateFailure(err)
	}
	if kind == CreateSharedPortGroup {
		var failure agent.VMError
		if errors.As(err, &failure) && (failure.Code == sharedPortGroupConflict || failure.Code == "invalid_port_group") {
			return failure.Code, false
		}
		return sharedPortGroupUnconfirmed, true
	}
	if kind == BootUpdate {
		code, retry := updateDeliveryFailure(err)
		if code == "update_delivery_interrupted" {
			code = "update_boot_interrupted"
		}
		return code, retry
	}
	if kind == DeliverUpdate || kind == PlanUpdate || kind == PrepareUpdate {
		code, retry := updateDeliveryFailure(err)
		if kind != DeliverUpdate && code == "update_delivery_interrupted" {
			code = "update_plan_interrupted"
		}
		return code, retry
	}
	var iso media.Error
	if errors.As(err, &iso) {
		switch iso.Code {
		case "invalid_iso", "invalid_iso_auth", "invalid_iso_source", "iso_source_blocked", "iso_storage_unavailable",
			"iso_source_unapproved", "iso_source_redirect",
			"iso_cache_unavailable", "iso_sha512_unavailable", "iso_signature_unavailable", "iso_signature",
			"iso_disk_space", "iso_format", "iso_checksum", "iso_conflict", "iso_source_denied", "iso_source_missing",
			"iso_source_response", "host_identity":
			return iso.Code, false
		case "host_busy", "iso_transfer_interrupted", "iso_source_unavailable":
			return iso.Code, true
		}
	}
	var input agent.VMError
	if errors.As(err, &input) {
		if kind == VerifyBackup && backup.VerificationFailure(input.Code) {
			return input.Code, false
		}
		if kind == RetainBackups {
			switch input.Code {
			case "invalid_backup_retention", "backup_retention_changed", "backup_catalog_integrity", "backup_catalog_missing", "backup_retention_conflict", "backup_retention_failed", "backup_retention_unavailable", "backup_retention_unknown", "backup_repository_unavailable":
				return input.Code, false
			}
		}
		if kind == CreateBackup && backup.CreationFailure(input.Code) {
			return input.Code, false
		}
		if kind == FilesystemSnapshot && compute.FilesystemSnapshotFailure(input.Code) {
			return input.Code, false
		}
		if kind == FilesystemSnapshotRestore && compute.FilesystemSnapshotRestoreFailure(input.Code) {
			return input.Code, false
		}
		if kind == RestoreBackup && backup.RestoreFailure(input.Code) {
			return input.Code, false
		}
		if kind == RestoreBackupDisk && backup.DiskRestoreFailure(input.Code) {
			return input.Code, false
		}
		if kind == PrepareBackupFiles && backup.FilePreparationFailure(input.Code) {
			return input.Code, false
		}
		if (kind == CheckBackup || kind == CheckReplicaRestore || kind == CheckReplicaNetwork) && backup.RestoreCheckFailure(input.Code) {
			return input.Code, false
		}
		if kind == CopyBackup && backup.CopyFailure(input.Code) {
			return input.Code, false
		}
		if kind == ImportVM && compute.ValidVMImportError(input.Code) {
			return input.Code, false
		}
		if kind == ExportVM && (input.Code == "invalid_vm_export" || compute.ValidVMExportError(input.Code)) {
			return input.Code, false
		}
		if kind == MoveVMStorage && (input.Code == "invalid_vm_storage_move" || compute.ValidStorageMoveError(input.Code)) {
			return input.Code, false
		}
		if kind == ReplicateLocalDisk && (compute.LocalReplicationFailure(input.Code) ||
			input.Code == "invalid_vm_replication" || input.Code == compute.LocalReplicationUnknown ||
			input.Code == localReplicationPlanChanged || input.Code == localReplicationRevoked) {
			return input.Code, false
		}
		if kind == ReplicatePeerDisk {
			if compute.LocalReplicationFailure(input.Code) {
				return input.Code, false
			}
			switch input.Code {
			case "invalid_replica_transfer", "replica_transfer_integrity", peerReplicationRevoked, peerReplicationUnconfirmed, localReplicationPlanChanged:
				return input.Code, false
			case "replica_transfer_unavailable", "replica_transfer_interrupted", "replica_transfer_missing",
				"replica_transfer_capacity", "replica_transfer_conflict", agent.ReplicaTransferBaseError:
				return input.Code, true
			}
		}
		if kind == ChangeContainer && container.ValidJobError(input.Code) {
			return input.Code, false
		}
		switch input.Code {
		case "invalid_backup_verification", "backup_verify_conflict", "backup_verify_unavailable", "backup_verify_timeout":
			return input.Code, false
		case "invalid_backup_creation", "backup_create_unavailable", "backup_create_timeout":
			return input.Code, false
		case "invalid_snapshot_rotation", "snapshot_authorization_revoked", filesystemSnapshotUnconfirmed:
			return input.Code, false
		case "invalid_snapshot_restore", filesystemRestorePermission, filesystemRestoreUnconfirmed:
			return input.Code, false
		case "invalid_backup_restore", "backup_restore_unavailable", "backup_restore_timeout", backupReplacementPermission, backupReplacementUnconfirmed:
			return input.Code, false
		case "invalid_backup_disk_restore", "backup_disk_restore_unavailable":
			return input.Code, false
		case "invalid_backup_file_preparation", "backup_file_preparation_unavailable",
			"backup_file_preparation_conflict", "backup_file_preparation_timeout":
			return input.Code, false
		case "invalid_backup_check", "backup_check_conflict", "backup_check_unknown", replicaExerciseRevoked, replicaExerciseUnknown:
			return input.Code, false
		case "invalid_backup_copy", "backup_copy_unavailable", "backup_copy_unknown":
			return input.Code, false
		case "invalid_vm", "host_not_found", "host_identity", "compute_unavailable",
			"vm_firmware_unavailable", "vm_sata_unavailable", "vm_modern_cpu_unavailable", "vm_storage_policy_mismatch", "vm_zfs_pool_unavailable", "vm_zfs_volume_changed", "vm_system_datastore_unavailable",
			"vm_capacity", "vm_disk_capacity", "vm_iso_missing", "kvm_unavailable", "vm_definition_conflict", "vm_start_failed",
			"vm_ha_reserve", "vm_ha_admission_unavailable", "vm_guest_policy_unavailable", "vm_cpu_policy_unavailable", "vm_nic_model_unavailable",
			"vm_nested_unavailable", "vm_nested_kvm_unavailable", "vm_nested_cpu_unavailable", "vm_nested_module_disabled",
			"vm_network_missing", "vm_network_adapter_missing", "invalid_port_group", "port_group_exists", "port_group_switch_conflict",
			"port_group_in_use", "port_group_plan_changed", "port_group_name_unchanged",
			"invalid_installation", "vm_not_found", "vm_iso_changed", "vm_iso_locked", "vm_iso_pin_unavailable", "vm_autoinstall_pending",
			"iso_library_invalid", "iso_store_unavailable", "iso_peer_unavailable", "vm_iso_format", "invalid_iso",
			"iso_delete_in_use", "iso_delete_reference_unknown", "iso_delete_unavailable":
			return input.Code, false
		case "vm_autoinstall_unavailable", "vm_autoinstall_profile", "vm_autoinstall_failed",
			"vm_autoinstall_verification", "vm_autoinstall_interrupted", "vm_autoinstall_timeout",
			"permission_denied", "invalid_vm_power", "vm_power_state", "vm_power_conflict", "vm_shutdown_timeout", "vm_shutdown_protected", "vm_ownership_unconfirmed", "vm_ownership_recovery_held",
			"invalid_vm_edit", "invalid_vm_cpu_topology", "invalid_vm_cpu_policy", "vm_edit_conflict", "vm_revision_changed", "vm_edit_active", "vm_start_policy_unavailable",
			"vm_start_dependency_cycle", "vm_start_dependency_unavailable",
			"vm_memory_balloon_unavailable", "vm_memory_balloon_range",
			"vm_memory_target_inactive", "vm_memory_target_pending", "vm_memory_target_unconfirmed",
			"vm_memory_hotplug_unsupported", "vm_memory_hotplug_inactive", "vm_memory_hotplug_capacity", "vm_memory_hotplug_conflict",
			"vm_memory_hotplug_host_memory", "vm_memory_hotplug_ha_capacity",
			"vm_data_disk_unsupported", "vm_data_disk_inactive", "vm_data_disk_controller_in_use", "vm_data_disk_conflict", "vm_data_disk_slots_full", "vm_data_disk_local_only", "vm_data_disk_storage_unavailable",
			"vm_data_disk_file_unavailable", "vm_data_disk_transfer_active", "vm_data_disk_transfer_conflict", "vm_data_disk_transfer_attached", "vm_data_disk_transfer_mount",
			"vm_data_disk_remove_active", "vm_data_disk_remove_conflict", "vm_data_disk_remove_connected", "vm_data_disk_remove_snapshots", "vm_data_disk_remove_in_progress",
			"vm_network_hotplug_unsupported", "vm_network_hotplug_conflict", "vm_network_hotplug_inactive", "vm_network_hotplug_boot_order",
			"vm_cpu_hotplug_unsupported", "vm_cpu_hotplug_conflict", "vm_cpu_hotplug_inactive", "vm_cpu_hotplug_capacity",
			"invalid_vm_delete", "vm_delete_storage", "vm_delete_active", "vm_delete_protected", "vm_delete_conflict", "vm_retired",
			"backup_restore_replacement_in_progress", "vm_storage_move_in_progress", "vm_storage_move_release_unconfirmed", storageBalanceChanged:
			return input.Code, false
		case "invalid_vm_disk_resize", "vm_disk_resize_conflict", "vm_disk_resize_size", "vm_disk_resize_running", "vm_disk_resize_unsupported", "vm_disk_resize_external_bitmap",
			"vm_data_disk_resize_conflict", "vm_data_disk_resize_size", "vm_data_disk_resize_state", "vm_data_disk_resize_unsupported", "vm_data_disk_resize_in_progress":
			return input.Code, false
		case "invalid_vm_disk_limits", "vm_disk_limits_conflict", "vm_disk_limits_unsupported":
			return input.Code, false
		case "invalid_zfs_change", "zfs_pool_not_found", "zfs_dataset_changed", "zfs_change_unsupported", "zfs_snapshot_exists":
			return input.Code, false
		case "invalid_zfs_pool", "zfs_scrub_blocked", "zfs_scrub_conflict", "zfs_scrub_canceled", "zfs_scrub_data_errors", "zfs_scrub_not_observed":
			return input.Code, false
		case "invalid_zfs_pool_create", "zfs_pool_disk_changed", "zfs_pool_name_in_use", "zfs_pool_create_conflict", "zfs_pool_create_unsupported":
			return input.Code, false
		case "invalid_local_datastore_change", "local_datastore_disk_changed", "local_datastore_conflict",
			"local_datastore_unsupported", "local_datastore_in_use":
			return input.Code, false
		case "local_datastore_unconfirmed", "local_datastore_link_pending", "local_datastore_format_review":
			return input.Code, true
		case "invalid_multipath_change", "multipath_last_path", "multipath_path_changed", "multipath_path_offline":
			return input.Code, false
		case "multipath_unavailable", "multipath_unconfirmed":
			return input.Code, true
		case "zfs_change_unconfirmed", "zfs_scrub_unconfirmed", "zfs_scrub_unavailable", "zfs_pool_create_unconfirmed":
			return input.Code, true
		case "host_busy", "vm_result_unknown", "vm_power_unknown", "vm_delete_unknown", "vm_disk_resize_unknown", "vm_disk_limits_unknown", "vm_import_unknown", "vm_export_unknown", "vm_network_hotplug_pending", "vm_cpu_hotplug_pending", "vm_memory_hotplug_pending", "vm_data_disk_pending":
			return input.Code, true
		case "vm_disk_resize_external_bitmap_pending":
			return input.Code, kind == ResizeVMDisk
		case "vm_data_disk_transfer_pending", "vm_data_disk_remove_pending":
			return input.Code, true
		case "vm_import_origin_unavailable":
			return input.Code, kind == ImportVM
		case "vxlan_apply_unconfirmed", "vxlan_rollback_unconfirmed":
			return input.Code, true
		case "invalid_vxlan", "vxlan_change_rejected", "vxlan_rolled_back":
			return input.Code, false
		case "invalid_uplink", "uplink_protected", "uplink_changed", "uplink_vlan_in_use", "uplink_default_in_use", "uplink_unsupported":
			return input.Code, false
		case "uplink_unconfirmed":
			return input.Code, true
		case "vm_network_unavailable":
			return input.Code, portGroupJob(kind) || kind == ChangeGuestUplink
		}
	}
	var response *agent.HTTPError
	if errors.As(err, &response) {
		switch response.Status {
		case http.StatusNotFound, http.StatusMethodNotAllowed:
			if kind == DownloadISO {
				return "iso_storage_unavailable", false
			}
			if kind == ChangeZFSDataset {
				return "zfs_change_unsupported", false
			}
			if kind == ChangeMultipath {
				return "multipath_unavailable", false
			}
			if kind == ScrubZFS {
				return "zfs_scrub_unconfirmed", true
			}
			if kind == CreateZFSPool {
				return "zfs_pool_create_unconfirmed", true
			}
			if kind == ChangeLocalDatastore {
				return "local_datastore_unsupported", false
			}
			return "compute_unavailable", false
		case http.StatusUnauthorized, http.StatusForbidden:
			return "host_token", false
		}
	}
	return "host_unavailable", true
}

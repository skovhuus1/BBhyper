package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"virtualization-platform/backend/api"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/catalog"
	"virtualization-platform/backend/config"
	"virtualization-platform/backend/features"
	"virtualization-platform/backend/inventory"
	"virtualization-platform/backend/jobs"
	"virtualization-platform/backend/nodepreflight/bmcinstall"
	"virtualization-platform/backend/notifications"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/backend/updatecenter"
	"virtualization-platform/migrations"
	"virtualization-platform/update-engine"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, logger); err != nil {
		logger.Error("BBhyper could not start or continue", "error", err.Error())
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger) error {
	settings, err := config.Load()
	if err != nil {
		return err
	}
	privateRelay := os.Getenv("BBHYPER_NOTIFICATION_SMTP_RELAY")
	if privateRelay != "" && !notifications.ValidRelay(privateRelay) {
		return errors.New("BBHYPER_NOTIFICATION_SMTP_RELAY must be a host and port")
	}
	registry, err := features.Load()
	if err != nil {
		return err
	}
	startup, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	db, err := pgxpool.New(startup, settings.PostgresDSN)
	if err != nil {
		return errors.New("invalid PostgreSQL connection configuration")
	}
	defer db.Close()
	if err := db.Ping(startup); err != nil {
		return errors.New("PostgreSQL is unavailable")
	}
	redisOptions, err := redis.ParseURL(settings.RedisURL)
	if err != nil {
		return errors.New("invalid Redis connection configuration")
	}
	redisClient := redis.NewClient(redisOptions)
	defer redisClient.Close()
	if err := redisClient.Ping(startup).Err(); err != nil {
		return errors.New("Redis is unavailable")
	}
	if err := migrations.Apply(startup, db, logger); err != nil {
		return err
	}
	installerAccount, err := auth.ParseInstallerAccount(settings.InstallerAccount)
	if err != nil {
		return err
	}
	authentication, err := auth.New(db, settings.BootstrapToken, settings.MasterKey, installerAccount)
	if err != nil {
		return err
	}
	if err := authentication.ConfigureDirectory(os.Getenv("BBHYPER_DIRECTORY_FILE")); err != nil {
		logger.Error("directory configuration unavailable, only local accounts can sign in")
	}
	needsSetup, err := authentication.SetupRequired(startup)
	if err != nil {
		return errors.New("could not read first-run setup state")
	}
	if needsSetup && len(settings.BootstrapToken) < 32 {
		return errors.New("first-run setup requires a bootstrap token of at least 32 bytes")
	}

	vault, err := secrets.New(settings.MasterKey)
	if err != nil {
		return err
	}
	inventoryService := inventory.New(db, vault, settings.AgentIdentity, settings.MetricsRetention)
	notificationService := notifications.New(db, vault, privateRelay)
	updateService := updatecenter.Load()
	bmcInstaller := bmcinstall.New(db, vault, updateService, inventoryService)
	jobService := jobs.New(db, vault, inventoryService.CreateVM, inventoryService.DownloadISO,
		inventoryService.FinishInstallation, inventoryService.CleanupISO, inventoryService.VerifyUbuntu, inventoryService.ApplyPortGroup,
		jobs.NativeWorkerOperations{PowerVM: inventoryService.PowerVM, EditVM: inventoryService.EditVM, ResizeVMDisk: inventoryService.ResizeVMDisk,
			ImportVM:               inventoryService.ImportVM,
			ExportVM:               inventoryService.ExportVM,
			MoveVMStorage:          inventoryService.MoveVMStorage,
			ReplicateLocalDisk:     inventoryService.ReplicateLocalDisk,
			CopyReplicaPoint:       inventoryService.CopyReplicaPoint,
			VerifyBackup:           inventoryService.VerifyBackup,
			RetainBackups:          inventoryService.RunBackupRetention,
			CreateBackup:           inventoryService.CreateBackup,
			FilesystemSnapshot:     inventoryService.FilesystemSnapshot,
			SnapshotRestore:        inventoryService.RestoreFilesystemSnapshot,
			SnapshotCatalog:        inventoryService.FilesystemSnapshotCatalog,
			RestoreBackup:          inventoryService.RestoreBackup,
			RestoreBackupDisk:      inventoryService.RestoreBackupDisk,
			PrepareBackupFiles:     inventoryService.PrepareBackupFiles,
			CheckBackup:            inventoryService.CheckBackup,
			CheckReplicaRestore:    inventoryService.CheckReplicaRestore,
			CheckReplicaNetwork:    inventoryService.CheckReplicaNetwork,
			OpenReplicaParticipant: inventoryService.OpenReplicaExerciseParticipant,
			CopyBackup:             inventoryService.CopyBackup,
			SetVMDiskLimits:        inventoryService.SetVMDiskLimits, DeleteVM: inventoryService.DeleteVM,
			ChangeZFSDataset:     inventoryService.ChangeZFSDataset,
			ChangeMultipath:      inventoryService.ChangeMultipathPath,
			ScrubZFS:             inventoryService.ScrubZFS,
			CreateZFSPool:        inventoryService.CreateZFSPool,
			ChangeLocalDatastore: inventoryService.ChangeLocalDatastore,
			ContainerJob:         inventoryService.ContainerJob, DownloadUpdate: updateService.Download,
			PlanUpdate: inventoryService.PlanUpdate, ControlBootUpdate: inventoryService.ControlBootUpdate, ControlRolloutMove: inventoryService.ControlRolloutMove, CopyPeerISO: inventoryService.CopyPeerISO,
			ControlHostRestart: inventoryService.ControlHostRestart,
			QuorumMembership:   inventoryService.ChangeQuorumMembership,
			QuorumProvision:    inventoryService.ProvisionQuorum,
			DeleteISO:          inventoryService.DeleteISO,
			ApplyGuestUplink:   inventoryService.ApplyGuestUplink,
			DeliverUpdate: func(ctx context.Context, org, host, channel, id string) (update.StagedUpdate, error) {
				delivery, err := updateService.OpenDelivery(ctx, channel, id)
				if err != nil {
					return update.StagedUpdate{}, err
				}
				defer delivery.Close()
				return inventoryService.DeliverUpdate(ctx, org, host, delivery)
			},
			VXLAN: jobs.VXLANWorkerOperations{Apply: inventoryService.ApplyVXLAN, Inspect: inventoryService.InspectVXLAN}})
	osCatalog, err := catalog.New(db)
	if err != nil {
		return err
	}
	pollContext, stopPolling := context.WithCancel(ctx)
	var workers sync.WaitGroup
	workers.Go(func() { authentication.RunDirectory(pollContext, logger) })
	workers.Go(func() { inventoryService.Poll(pollContext, logger) })
	workers.Go(func() { inventoryService.PollBootstrapEnrollments(pollContext, logger) })
	workers.Go(func() { bmcInstaller.Run(pollContext, logger) })
	workers.Go(func() { inventoryService.PruneMetricHistory(pollContext, logger) })
	workers.Go(func() { notificationService.Run(pollContext, logger) })
	workers.Go(func() {
		jobService.Run(pollContext, logger,
			jobs.CheckReplicaRestore,
			jobs.CheckReplicaNetwork,
			jobs.CreateVM, jobs.ImportVM, jobs.ExportVM, jobs.PowerVM, jobs.EditVM, jobs.ResizeVMDisk, jobs.SetVMDiskLimits, jobs.MoveVMStorage, jobs.ReplicateLocalDisk, jobs.ReplicatePeerDisk, jobs.DeleteVM, jobs.ChangeContainer,
			jobs.DownloadISO, jobs.DeleteISO, jobs.DownloadUpdate, jobs.DeliverUpdate, jobs.PlanUpdate, jobs.PrepareUpdate,
			jobs.BootUpdate, jobs.RestartHost, jobs.ChangeQuorumMembership, jobs.ProvisionQuorumMember, jobs.FinishInstallation, jobs.CreateVMWithMedia, jobs.VerifyBackup, jobs.RetainBackups, jobs.CreateBackup, jobs.FilesystemSnapshot, jobs.FilesystemSnapshotRestore, jobs.RestoreBackup, jobs.RestoreBackupDisk, jobs.PrepareBackupFiles, jobs.CheckBackup, jobs.CopyBackup,
			jobs.CreatePortGroup, jobs.RenamePortGroup, jobs.RemovePortGroup, jobs.CreateSharedPortGroup, jobs.ChangeGuestUplink,
			jobs.ChangeVXLAN, jobs.ChangeZFSDataset, jobs.ScrubZFS, jobs.CreateZFSPool, jobs.ChangeMultipath, jobs.ChangeLocalDatastore)
	})
	workers.Go(func() { jobService.RunCrossCluster(pollContext, logger) })
	workers.Go(func() { jobService.RunISOCleanup(pollContext, logger) })
	workers.Go(func() { jobService.RunStorageBalancing(pollContext, logger) })
	workers.Go(func() { jobService.RunBackupCheckSchedules(pollContext, logger, inventoryService.BackupCatalog) })
	if address := os.Getenv("BBHYPER_SYSLOG_TCP"); address != "" {
		workers.Go(func() { jobService.RunSyslog(pollContext, logger, address) })
	}
	workers.Go(func() { jobService.RunBackupPlans(pollContext, logger) })
	workers.Go(func() {
		jobService.RunBackupRetentionPolicies(pollContext, logger, inventoryService.PreviewBackupRetention)
	})
	workers.Go(func() { jobService.RunFilesystemSnapshotPlans(pollContext, logger) })
	workers.Go(func() { jobService.RunLocalReplicationPlans(pollContext, logger) })
	workers.Go(func() { jobService.RunPeerReplicationPlans(pollContext, logger) })
	workers.Go(func() { jobService.RunReplicationAlerts(pollContext, logger) })
	workers.Go(func() { jobService.RunRecoveryPlanExercises(pollContext, logger) })
	workers.Go(func() { osCatalog.Run(pollContext, logger) })
	defer func() {
		stopPolling()
		workers.Wait()
	}()
	service := api.New(logger, db, redisClient, authentication, registry, inventoryService, jobService, osCatalog, notificationService,
		settings.LocalAgent, settings.PublicOrigin, settings.SecureCookies, bmcInstaller, updateService)
	if err := service.ConfigureOIDC(os.Getenv("BBHYPER_OIDC_FILE")); err != nil {
		logger.Error("OIDC configuration invalid, federated login unavailable")
	}
	server := &http.Server{
		Addr: settings.Bind, Handler: service.Handler(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 90 * time.Second,
	}
	errorsCh := make(chan error, 1)
	go func() {
		logger.Info("BBhyper API listening", "address", settings.Bind, "setup_required", needsSetup)
		errorsCh <- server.ListenAndServe()
	}()
	select {
	case err := <-errorsCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdown, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelShutdown()
		return server.Shutdown(shutdown)
	}
}

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/media"
	"virtualization-platform/backup-engine"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/host-os"
	"virtualization-platform/network-engine"
	"virtualization-platform/update-engine"
)

var version = "0.1.0"

func main() {
	listen := flag.String("listen", "127.0.0.1:9450", "HTTPS management address")
	stateDir := flag.String("state-dir", "/etc/bbhyper-agent", "Directory containing the identity and TLS files")
	showVersion := flag.Bool("version", false, "Print agent version")
	prepareHostConsole := flag.Bool("prepare-host-console", false, "Prepare the private systemd host console socket")
	serveHostConsole := flag.Bool("serve-host-console", false, "Serve one root terminal from the private systemd socket")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch {
	case *prepareHostConsole:
		err = agent.PrepareHostConsole(ctx)
	case *serveHostConsole:
		err = agent.ServeHostConsole()
	default:
		err = run(ctx, *listen, *stateDir, logger)
	}
	if err != nil {
		logger.Error("BBhyper agent stopped", "error", err.Error())
		os.Exit(1)
	}
}

func run(ctx context.Context, listen, stateDir string, logger *slog.Logger) error {
	if runtime.GOOS != "linux" {
		return errors.New("the BBhyper agent requires Linux")
	}
	id, err := os.ReadFile(filepath.Join(stateDir, "agent-id"))
	if err != nil || !agent.ValidID(strings.TrimSpace(string(id))) {
		return errors.New("cannot load agent identity")
	}
	token, err := os.ReadFile(filepath.Join(stateDir, "token"))
	if err != nil {
		return errors.New("cannot load agent token")
	}
	defer clear(token)
	authority, err := os.ReadFile(filepath.Join(stateDir, "controller-ca.crt"))
	if err != nil {
		return errors.New("cannot load agent controller trust")
	}
	tlsConfig, err := agent.ServerTLS(authority)
	if err != nil {
		return err
	}
	role := hostos.InstallationRole()
	guestRuntime := hostos.GuestRuntimeAllowed(role)
	var importer *media.Downloader
	if guestRuntime {
		importer, err = media.NewDownloaderWithApprovedOrigins(compute.MediaDir, os.Getenv("BBHYPER_ISO_HTTPS_ORIGINS"))
		if err != nil {
			return err
		}
		if err := compute.EnsureVMTransferRuntime(ctx); err != nil {
			logger.Warn("prepare VM transfer runtime", "error", err.Error())
		}
		startup, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := network.RestoreGuestUplinks(startup)
		cancel()
		if err != nil {
			logger.Warn("restore guest uplinks", "error", err.Error())
		}
	}
	provider := agent.Linux{AgentID: strings.TrimSpace(string(id)), Version: version, ISOPeer: guestRuntime,
		Disks: &agent.DiskMonitor{}, GuestIPs: &network.GuestAddressMonitor{}, ZFSPerformance: &agent.ZFSPerformanceMonitor{}}
	if system, err := os.OpenRoot("/"); err == nil {
		receipt, receiptErr := update.BootedNodeInstall(system, version)
		system.Close()
		if receiptErr != nil {
			logger.Warn("read offline update receipt", "error", receiptErr.Error())
		}
		provider.UpdateInstall = receipt
	}
	receiver := configuredUpdates(logger)
	provider.BootUpdates = receiver.BootUpdatesAvailable()
	provider.BootReboot = receiver.BootRebootAvailable()
	hostRestart := agent.NewHostRestartControl(logger)
	provider.HostRestart = hostRestart != nil
	hostConsole, err := agent.NewHostConsole(ctx)
	if err != nil {
		logger.Warn("could not prepare host console", "error", err.Error())
	}
	provider.HostConsole = hostConsole != nil
	operations := agent.NativeOperations{BackupCatalog: provider.BackupCatalog, VerifyBackup: provider.VerifyBackup, CreateBackup: provider.CreateBackup,
		TestS3Connection:         provider.TestS3Connection,
		RegisterS3Repository:     provider.RegisterS3Repository,
		TestSFTPConnection:       provider.TestSFTPConnection,
		RegisterSFTPRepository:   provider.RegisterSFTPRepository,
		TestWebDAVConnection:     provider.TestWebDAVConnection,
		RegisterWebDAVRepository: provider.RegisterWebDAVRepository,
		NativeBackupNode:         provider.ConfigureNativeBackupNode,
		TestFTPSConnection:       provider.TestFTPSConnection,
		RegisterFTPSRepository:   provider.RegisterFTPSRepository,
		TestRsyncConnection:      provider.TestRsyncConnection,
		RegisterRsyncRepository:  provider.RegisterRsyncRepository,
		TestNFSConnection:        provider.TestNFSConnection,
		RegisterNFSRepository:    provider.RegisterNFSRepository,
		TestSMBConnection:        provider.TestSMBConnection,
		RegisterSMBRepository:    provider.RegisterSMBRepository,
		ListLocalBackupStorage:   provider.ListLocalBackupStorage,
		TestLocalRepository:      provider.TestLocalRepository,
		RegisterLocalRepository:  provider.RegisterLocalRepository,
		PreviewBackupRetention:   provider.PreviewBackupRetention, RunBackupRetention: provider.RunBackupRetention,
		FilesystemSnapshot: provider.FilesystemSnapshot,
		SnapshotRestore:    provider.RestoreFilesystemSnapshot,
		SnapshotCatalog:    provider.FilesystemSnapshotCatalog,
		HostRestart:        hostRestart,
		ManagementGateway:  agent.ControlManagementGateway,
		HostConsole:        hostConsole,
		ConsolePreview:     compute.CaptureConsoleFrame,
		QuorumObservation:  cluster.ObserveLocalQuorum,
		QuorumMembership:   cluster.ChangeHostMembership,
		QuorumProvision:    provider.ProvisionQuorum,
		QuorumCertificates: provider.QuorumCertificates,
		HAFailovers:        cluster.ReadLocalHAEvents,
		RestoreBackup:      provider.RestoreBackup, RestoreBackupDisk: provider.RestoreBackupDisk,
		PrepareBackupFiles: provider.PrepareBackupFiles,
		CheckBackup:        provider.CheckBackup, CopyBackup: provider.CopyBackup, SSHAccess: provider.SSHAccess,
		CheckReplicaRestore:   provider.CheckReplicaRestore,
		CheckReplicaNetwork:   provider.CheckReplicaNetwork,
		ReplicaExerciseStream: compute.OpenReplicaExerciseParticipant,
		PowerVM:               provider.PowerVM, ShutdownProgress: provider.ShutdownProgress, EditVM: provider.EditVM,
		ResizeVMDisk: provider.ResizeVMDisk, SetVMDiskLimits: provider.SetVMDiskLimits, DeleteVM: provider.DeleteVM,
		Docker:                provider.Docker,
		VMGuestAgent:          provider.VMGuestAgent,
		VMBackupTracking:      provider.VMBackupTracking,
		ResetVMBackupTracking: provider.ResetVMBackupTracking,
		PreviewDiskImport:     provider.PreviewDiskImport, ImportVM: provider.ImportVM,
		ExportVM: provider.ExportVM, OpenVMExport: compute.OpenVMExport, MoveVMStorage: provider.MoveVMStorage,
		ReplicateLocalDisk: provider.ReplicateLocalDisk,
		ContainerJob:       provider.ContainerJob, BrowseISO: provider.BrowseISO, VerifyISOShare: provider.VerifyISOShare,
		ReadRecoveryDisks:       provider.ReadRecoveryDisks,
		InspectRecoveryDisk:     provider.InspectRecoveryDisk,
		BrowseRecoveryDisk:      provider.BrowseRecoveryDisk,
		BackupMount:             provider.BackupMount,
		PrepareRecoveryDownload: provider.PrepareRecoveryDownload,
		OpenRecoveryDownload:    compute.OpenRecoveryDownload,
		QuorumRecovery:          provider.QuorumRecovery,
		VerifyQuorumRecovery:    provider.VerifyQuorumRecovery,
		ReadZFSDatasets:         provider.ReadZFSDatasets,
		ChangeMultipathPath:     provider.ChangeMultipathPath,
		ChangeZFSDataset:        provider.ChangeZFSDataset,
		ReadZFSScrub:            provider.ReadZFSScrub,
		ScrubZFS:                provider.ScrubZFS,
		ReadZFSPoolCandidates:   provider.ReadZFSPoolCandidates,
		CreateZFSPool:           provider.CreateZFSPool,
		ListLocalDatastores:     provider.ListLocalDatastores,
		ChangeLocalDatastore:    provider.ChangeLocalDatastore,
		UpdateReceiver:          receiver,
		VXLAN:                   agent.VXLANOperations{Preview: provider.PlanVXLAN, Apply: provider.ApplyVXLAN, Inspect: provider.InspectVXLAN},
		Uplinks: agent.UplinkOperations{Read: provider.ReadGuestUplinks, Preview: provider.PlanGuestUplink,
			Apply: provider.ApplyGuestUplink},
		SharedLAN: agent.SharedLANOperations{
			Status: provider.SharedLANStatus, Preview: provider.PlanSharedLAN, Apply: provider.ApplySharedLAN,
			Confirm: provider.ConfirmSharedLAN, Rollback: provider.RollbackSharedLAN,
		},
		PortMirrors: agent.PortMirrorOperations{
			List: provider.ListPortMirrors, Preview: provider.PreviewPortMirror,
			Apply: provider.ApplyPortMirror, Stop: provider.StopPortMirror,
		},
	}
	newHandler := func(token string, control *tls.Config) (http.Handler, *tls.Config, error) {
		if !guestRuntime {
			nodeOperations := agent.NativeOperations{
				HostRestart:       operations.HostRestart,
				ManagementGateway: operations.ManagementGateway,
				HostConsole:       operations.HostConsole,
				SSHAccess:         operations.SSHAccess,
				UpdateReceiver:    operations.UpdateReceiver,
			}
			switch role {
			case hostos.RoleBackup:
				nodeOperations.NativeBackupNode = operations.NativeBackupNode
			case hostos.RoleQuorum:
				nodeOperations.QuorumObservation = operations.QuorumObservation
				nodeOperations.QuorumRecovery = operations.QuorumRecovery
				nodeOperations.QuorumMembership = operations.QuorumMembership
				nodeOperations.QuorumProvision = operations.QuorumProvision
				nodeOperations.QuorumCertificates = operations.QuorumCertificates
			}
			handler, err := agent.Handler(token, provider.AgentID, provider.Inventory, nil, nil, nil, nil, nil, nil, nil, nodeOperations)
			return handler, control, err
		}
		peer, err := agent.NewISOPeer(control.ClientCAs)
		if err != nil {
			return nil, nil, err
		}
		native := operations
		native.ISOPeer = peer
		// Only the original local controller may authorize a new management binding.
		if control == tlsConfig && listen == "127.0.0.1:9450" && stateDir == "/etc/bbhyper-agent" && role == hostos.RoleAllInOne {
			native.LocalPairing = localPairing
		}
		handler, err := agent.Handler(token, provider.AgentID, provider.Inventory, provider.CreateVM,
			importer, provider.FinishInstallation, provider.VerifyUbuntu, provider.PlanPortGroup, provider.ApplyPortGroup,
			provider.OpenConsole, native)
		if err != nil {
			return nil, nil, err
		}
		return peer.Handler(handler), peer.TLS(control), nil
	}
	handler, controlTLS, err := newHandler(strings.TrimSpace(string(token)), tlsConfig)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr: listen, Handler: handler, TLSConfig: controlTLS,
		ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 6 * time.Second, WriteTimeout: 36 * time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 * 1024,
	}
	notifier, err := openSystemdNotifier()
	if err != nil {
		return err
	}
	defer notifier.close()
	var sockets net.ListenConfig
	listener, err := sockets.Listen(ctx, "tcp", listen)
	if err != nil {
		return err
	}
	defer listener.Close()
	monitor, endMonitor := context.WithCancel(ctx)
	defer endMonitor()
	go provider.Disks.Run(monitor)
	go provider.ZFSPerformance.Run(monitor)
	if guestRuntime {
		go provider.GuestIPs.Run(monitor)
		go compute.RunHAGuestChecks(monitor, logger)
		go runManagedBackupMounts(monitor)
	}
	if listen == "127.0.0.1:9450" {
		go serveManagedAgent(monitor, stateDir, logger, newHandler)
	}
	started := make(chan struct{})
	server.BaseContext = func(net.Listener) context.Context {
		close(started)
		return context.Background()
	}
	result := make(chan error, 1)
	go func() {
		result <- server.ServeTLS(listener, filepath.Join(stateDir, "tls.crt"), filepath.Join(stateDir, "tls.key"))
	}()
	var ready <-chan struct{} = started
	var watchdog <-chan time.Time
	for {
		select {
		case <-ready:
			ready = nil
			if err := notifier.send("READY=1"); err != nil {
				return err
			}
			logger.Info("BBhyper host agent listening", "address", listener.Addr().String())
			if notifier.interval > 0 {
				pulse := time.NewTicker(notifier.interval / 2)
				defer pulse.Stop()
				watchdog = pulse.C
			}
		case <-watchdog:
			if err := notifier.send("WATCHDOG=1"); err != nil {
				return err
			}
		case err := <-result:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case <-ctx.Done():
			_ = notifier.send("STOPPING=1")
			shutdown, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			return server.Shutdown(shutdown)
		}
	}
}

func runManagedBackupMounts(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		attempt, cancel := context.WithTimeout(ctx, 20*time.Second)
		backup.RefreshManagedBackupMounts(attempt)
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func configuredUpdates(logger *slog.Logger) *agent.UpdateReceiver {
	trust := strings.TrimSpace(os.Getenv("BBHYPER_UPDATE_TRUST_DIR"))
	if trust == "" {
		trust = "/etc/bbhyper/update-keys"
	}
	keys, err := update.LoadPublicKeys(trust)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		logger.Warn("Node update trust unavailable", "error", err.Error())
		return nil
	}
	channel := strings.TrimSpace(os.Getenv("BBHYPER_NODE_UPDATE_CHANNEL"))
	if channel == "" {
		channel = "stable"
		if strings.Contains(version, "-dev.") {
			channel = "development"
		} else if strings.Contains(version, "-beta.") {
			channel = "beta"
		}
	}
	receiver, err := agent.NewUpdateReceiver("/var/lib/bbhyper/node-updates", version, channel, keys)
	if err != nil {
		logger.Warn("Node update reception unavailable", "error", err.Error())
		return nil
	}
	if trust == "/etc/bbhyper/update-keys" {
		receiver.EnableBootUpdates(logger)
	}
	return receiver
}

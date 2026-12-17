package compute

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/host-os"
)

const transferRuntimeMarker = "/var/lib/bbhyper/content/.vm-transfer-v1"
const localDatastoreGenerator = "/usr/lib/systemd/system-generators/bbh-local-datastores"

// Only replace a known previously shipped unit. Local configurations may
// include different write scopes and must continue to be operator-owned.
var previousTransferUnits = map[string]string{
	"/etc/systemd/system/bbhyper-vm-import@.service":            "458700aa6b781d00a2803c7be61b772cb25d1e1d932452b9e210c61a8b6eae1d",
	"/etc/systemd/system/bbhyper-vm-storage-move@.service":      "ade61f25ada7f15c0ef8f886cc1d53b33312d645b404ca55d0a3d3c21f61716a",
	"/etc/systemd/system/bbhyper-vm-local-replication@.service": "2aafb836560f13fcd3b7d641494413339109c2910f9d91ca627c74e072eeb94b",
}

var transferRuntimePaths = []string{
	"/etc/systemd/system/bbhyper-checkpoint@.service",
	"/etc/systemd/system/bbhyper-checkpoint@.timer",
	"/etc/systemd/system/bbhyper-vm-import@.service",
	"/etc/systemd/system/bbhyper-vm-export@.service",
	"/etc/systemd/system/bbhyper-vm-storage-move@.service",
	"/etc/systemd/system/bbhyper-vm-local-replication@.service",
	"/etc/systemd/system/" + replicaRestoreCheckUnit + ".service",
	"/etc/systemd/system/" + replicaNetworkExerciseUnit + ".service",
	guestFilesystemUnitPath,
	filesystemRestoreUnitPath,
	"/etc/systemd/system/bbhyper-vm-disk.socket",
	"/etc/systemd/system/bbhyper-vm-disk@.service",
	"/etc/systemd/system/bbhyper-backup-verify@.service",
	"/etc/systemd/system/bbhyper-backup-verify-offsite@.service",
	"/etc/systemd/system/bbhyper-backup-retention@.service",
	"/etc/systemd/system/bbhyper-backup-create@.service",
	"/etc/systemd/system/bbhyper-backup-restore@.service",
	"/etc/systemd/system/bbhyper-backup-restore-offsite@.service",
	"/etc/systemd/system/bbhyper-backup-restore-fetch@.service",
	"/etc/systemd/system/bbhyper-backup-disk-restore@.service",
	"/etc/systemd/system/bbhyper-backup-disk-restore-storage@.service",
	"/etc/systemd/system/bbhyper-backup-disk-restore-fetch@.service",
	"/etc/systemd/system/bbhyper-backup-disk-restore-offsite@.service",
	"/etc/systemd/system/bbhyper-backup-file-prepare@.service",
	"/etc/systemd/system/bbhyper-backup-file-expiry.service",
	"/etc/systemd/system/bbhyper-backup-file-expiry.timer",
	"/etc/systemd/system/bbhyper-backup-check@.service",
	"/etc/systemd/system/bbhyper-backup-check-fetch@.service",
	"/etc/systemd/system/bbhyper-backup-check-remote@.service",
	"/etc/systemd/system/bbhyper-backup-copy@.service",
	"/etc/systemd/system/bbhyper-backup-copy-remote@.service",
	"/etc/systemd/system/bbh-backup-node.service",
	"/etc/systemd/system/bbh-local-datastore-check@.service",
	localDatastoreGenerator,
	"/etc/tmpfiles.d/bbhyper-disk-import.conf",
	"/etc/tmpfiles.d/bbhyper-recovery-downloads.conf",
	"/etc/tmpfiles.d/bbhyper-disk-restore-downloads.conf",
	"/etc/tmpfiles.d/bbhyper-vm-restore-downloads.conf",
}

// EnsureVMTransferRuntime runs on agent startup after either a fresh
// installation or an update. PID 1 gives the trusted Compute helper only the
// write access needed to provision the fixed runtime paths.
func EnsureVMTransferRuntime(ctx context.Context) error {
	if vmTransferRuntimeReady() {
		return nil
	}
	for _, path := range []string{imageTool, diskConverter, "/usr/lib/bbhyper/bbhyper-compute", "/run/systemd/system"} {
		if _, err := os.Stat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
	}
	prepare, cancel := context.WithTimeout(ctx, 17*time.Second)
	defer cancel()
	cmd := exec.CommandContext(prepare, "/usr/bin/systemd-run", "--quiet", "--wait", "--pipe", "--collect",
		"-p", "Type=oneshot", "-p", "TimeoutStartSec=14s", "-p", "ProtectSystem=strict", "-p", "ProtectHome=yes",
		"-p", "ReadWritePaths=/etc/systemd/system /usr/lib/systemd/system-generators /etc/tmpfiles.d /var/lib/bbhyper/content",
		"-p", "NoNewPrivileges=yes", "-p", "RestrictAddressFamilies=AF_UNIX AF_NETLINK",
		"--", "/usr/lib/bbhyper/bbhyper-compute", "prepare-vm-transfer-runtime")
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("prepare VM transfer runtime: %w: %s", err, output)
	}
	return nil
}

func PrepareVMTransferRuntime(ctx context.Context) error {
	if os.Geteuid() != 0 {
		return errors.New("VM transfer runtime preparation requires root")
	}
	if vmTransferRuntimeReady() {
		return nil
	}
	content := filepath.Dir(DiskImportInbox)
	return WithDefinitionLock(ctx, content, true, func() error {
		for _, path := range transferRuntimePaths {
			data, err := hostos.VMTransfer.ReadFile("rootfs" + path)
			if err != nil {
				return err
			}
			mode := os.FileMode(0644)
			if path == localDatastoreGenerator {
				mode = 0755
			}
			var installErr error
			if previousTransferUnit(path) {
				installErr = writeRuntimeFile(path, data, mode, true)
			} else {
				installErr = installRuntimeFile(path, data, mode)
			}
			if installErr != nil {
				return installErr
			}
		}
		if err := os.Mkdir(DiskImportInbox, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if !trustedImportDir(DiskImportInbox) {
			return errors.New("the disk import directory must be private and root-owned")
		}
		if output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "daemon-reload").CombinedOutput(); err != nil {
			return fmt.Errorf("load VM transfer services: %w: %s", err, output)
		}
		if !backupFileExpiryEnabled() {
			if output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "enable", "--now", backupFileExpiryTimer).CombinedOutput(); err != nil {
				return fmt.Errorf("enable offsite recovery cache expiry: %w: %s", err, output)
			}
		}
		return installRuntimeFile(transferRuntimeMarker, []byte("BBHyper VM transfer runtime\n"), 0600)
	})
}

func vmTransferRuntimeReady() bool {
	if runtimeFile(transferRuntimeMarker) != nil || !trustedImportDir(DiskImportInbox) || !backupFileExpiryEnabled() {
		return false
	}
	for _, path := range transferRuntimePaths {
		if runtimeFile(path) != nil || previousTransferUnit(path) {
			return false
		}
	}
	return true
}

func previousTransferUnit(path string) bool {
	expected, ok := previousTransferUnits[path]
	if (!ok && path != localDatastoreGenerator) || runtimeFile(path) != nil {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || info.Size() > 4096 {
		return false
	}
	current, err := os.ReadFile(path)
	if path == localDatastoreGenerator {
		// Older ISOs installed this exact script as data. Never make a
		// locally modified generator executable or replace its contents.
		return err == nil && legacyDatastoreGenerator(info.Mode(), current)
	}
	return err == nil && fmt.Sprintf("%x", sha256.Sum256(current)) == expected
}

func legacyDatastoreGenerator(mode os.FileMode, data []byte) bool {
	original, err := hostos.VMTransfer.ReadFile("rootfs" + localDatastoreGenerator)
	return err == nil && mode == 0644 && bytes.Equal(data, original)
}

func runtimeFile(path string) error {
	var info unix.Stat_t
	if err := unix.Lstat(path, &info); err != nil {
		return err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Uid != 0 || info.Mode&0022 != 0 {
		return fmt.Errorf("VM transfer runtime file %s must be a root-owned regular file", path)
	}
	return nil
}

func installRuntimeFile(path string, data []byte, mode os.FileMode) error {
	if err := runtimeFile(path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeRuntimeFile(path, data, mode, false)
}

func writeRuntimeFile(path string, data []byte, mode os.FileMode, replace bool) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".bbhyper-runtime-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := temp.Chmod(mode); err != nil {
		return err
	}
	if _, err := temp.Write(data); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if replace {
		if err := os.Rename(temp.Name(), path); err != nil {
			return err
		}
		return SyncDefinitions(dir)
	}
	if err := os.Link(temp.Name(), path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return runtimeFile(path)
		}
		return err
	}
	return SyncDefinitions(dir)
}

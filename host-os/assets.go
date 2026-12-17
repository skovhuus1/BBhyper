package hostos

import "embed"

// VMTransfer carries the same service definitions in the ISO and the signed
// compute binary. Older nodes can receive the binary through their existing
// update file layout, then provision the additive runtime files on startup.
//
//go:embed rootfs/etc/systemd/system/bbhyper-vm-import@.service rootfs/etc/systemd/system/bbhyper-vm-export@.service rootfs/etc/systemd/system/bbhyper-backup-verify@.service rootfs/etc/systemd/system/bbhyper-backup-create@.service rootfs/etc/systemd/system/bbhyper-backup-restore@.service rootfs/etc/systemd/system/bbhyper-backup-check@.service rootfs/etc/systemd/system/bbhyper-backup-copy@.service rootfs/etc/systemd/system/bbhyper-backup-copy-remote@.service rootfs/etc/tmpfiles.d/bbhyper-disk-import.conf
//go:embed rootfs/etc/systemd/system/bbhyper-backup-verify-offsite@.service rootfs/etc/systemd/system/bbhyper-backup-retention@.service rootfs/etc/systemd/system/bbhyper-backup-check-fetch@.service rootfs/etc/systemd/system/bbhyper-backup-check-remote@.service
//go:embed rootfs/etc/systemd/system/bbhyper-backup-disk-restore@.service
//go:embed rootfs/etc/systemd/system/bbhyper-backup-disk-restore-storage@.service
//go:embed rootfs/etc/systemd/system/bbhyper-backup-disk-restore-fetch@.service rootfs/etc/systemd/system/bbhyper-backup-disk-restore-offsite@.service rootfs/etc/tmpfiles.d/bbhyper-disk-restore-downloads.conf
//go:embed rootfs/etc/systemd/system/bbhyper-backup-restore-fetch@.service rootfs/etc/systemd/system/bbhyper-backup-restore-offsite@.service rootfs/etc/tmpfiles.d/bbhyper-vm-restore-downloads.conf
//go:embed rootfs/etc/systemd/system/bbhyper-backup-file-prepare@.service rootfs/etc/systemd/system/bbhyper-backup-file-expiry.service rootfs/etc/systemd/system/bbhyper-backup-file-expiry.timer
//go:embed rootfs/etc/systemd/system/bbhyper-vm-disk.socket rootfs/etc/systemd/system/bbhyper-vm-disk@.service
//go:embed rootfs/etc/systemd/system/bbhyper-vm-storage-move@.service
//go:embed rootfs/etc/systemd/system/bbhyper-checkpoint@.service rootfs/etc/systemd/system/bbhyper-checkpoint@.timer
//go:embed rootfs/etc/systemd/system/bbhyper-vm-local-replication@.service
//go:embed rootfs/etc/systemd/system/bbhyper-replica-restore-check@.service
//go:embed rootfs/etc/systemd/system/bbhyper-replica-exercise@.service
//go:embed rootfs/etc/systemd/system/bbhyper-guest-filesystem@.service
//go:embed rootfs/etc/systemd/system/bbhyper-snapshot-restore@.service
//go:embed rootfs/etc/systemd/system/bbh-backup-node.service
//go:embed rootfs/etc/tmpfiles.d/bbhyper-recovery-downloads.conf
//go:embed rootfs/etc/systemd/system/bbh-local-datastore-check@.service rootfs/usr/lib/systemd/system-generators/bbh-local-datastores
var VMTransfer embed.FS

// QuorumService lets an updated host install the same unit as a fresh ISO.
//
//go:embed rootfs/etc/systemd/system/bbh-quorum.service
var QuorumService []byte

// HostHeartbeatService is installed on demand on upgraded hosts.
//
//go:embed rootfs/etc/systemd/system/bbh-ha-heartbeat.service
var HostHeartbeatService []byte

//go:embed rootfs/etc/systemd/system/bbh-ha-activation.service
var HAActivationService []byte

//go:embed rootfs/etc/systemd/system/bbh-ha-activation.timer
var HAActivationTimer []byte

//go:embed rootfs/etc/systemd/system/bbh-ha-failover.service
var HAFailoverService []byte

//go:embed rootfs/etc/systemd/system/bbh-ha-failover.timer
var HAFailoverTimer []byte

// ManagedJoinUnits supplies the same retry service when updating an older ISO.
//
//go:embed rootfs/etc/systemd/system/bbh-managed-join.service rootfs/etc/systemd/system/bbh-managed-join.timer
var ManagedJoinUnits embed.FS

// ManagementGateway ships the local recovery runtime inside the signed compute binary.
//
//go:embed rootfs/usr/lib/bbhyper/bbhyper-management-gateway rootfs/etc/systemd/system/bbh-management-gateway.service rootfs/etc/systemd/system/bbh-management-gateway.timer
//go:embed rootfs/etc/systemd/system/bbh-management-gateway.socket rootfs/etc/systemd/system/bbh-management-gateway@.service
var ManagementGateway embed.FS

// InternetSharingUnit is installed at boot by the signed compute binary.
//
//go:embed rootfs/etc/systemd/system/bbh-guest-internet.service
var InternetSharingUnit []byte

// PlatformMetadataUnits carries the automatic metadata backup runtime for upgraded hosts.
//
//go:embed rootfs/etc/systemd/system/bbh-platform-metadata.service rootfs/etc/systemd/system/bbh-platform-metadata.timer
var PlatformMetadataUnits embed.FS

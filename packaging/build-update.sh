#!/bin/bash
set -euo pipefail

if [[ $# != 3 ]]; then
    echo "Usage: build-update.sh APPLIANCE_DIR OUTPUT_DIR VERSION" >&2
    exit 2
fi

root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
appliance=$(realpath -- "$1")
output=$(realpath -m -- "$2")
version=$3
if [[ ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+([+.-][A-Za-z0-9.+-]+)?$ ]]; then
    echo "Use a SemVer release version." >&2
    exit 2
fi
epoch=${SOURCE_DATE_EPOCH:-$(git -C "$root" log -1 --format=%ct)}
[[ $epoch =~ ^[0-9]+$ ]]

work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
stage="$work/rootfs"
install -d -m 0755 "$stage/usr/share/bbhyper/web" "$stage/usr/lib/bbhyper"
cp -a -- "$root/host-os/rootfs/." "$stage/"
# The signed compute binary provisions these additive runtime files. Keep the
# archive readable by the updater on nodes that predate these runtime services.
rm -- "$stage/etc/systemd/system/bbhyper-vm-import@.service" \
    "$stage/etc/systemd/system/bbhyper-vm-export@.service" \
    "$stage/etc/systemd/system/bbhyper-vm-disk.socket" \
    "$stage/etc/systemd/system/bbhyper-vm-disk@.service" \
    "$stage/etc/systemd/system/bbhyper-vm-storage-move@.service" \
    "$stage/etc/systemd/system/bbhyper-vm-local-replication@.service" \
    "$stage/etc/systemd/system/bbhyper-checkpoint@.service" \
    "$stage/etc/systemd/system/bbhyper-checkpoint@.timer" \
    "$stage/etc/systemd/system/bbhyper-replica-restore-check@.service" \
    "$stage/etc/systemd/system/bbhyper-replica-exercise@.service" \
    "$stage/etc/systemd/system/bbhyper-guest-filesystem@.service" \
    "$stage/etc/systemd/system/bbhyper-snapshot-restore@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-verify@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-verify-offsite@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-retention@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-create@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-restore@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-restore-fetch@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-restore-offsite@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-disk-restore@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-disk-restore-storage@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-disk-restore-fetch@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-disk-restore-offsite@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-file-prepare@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-file-expiry.service" \
    "$stage/etc/systemd/system/bbhyper-backup-file-expiry.timer" \
    "$stage/etc/systemd/system/bbhyper-backup-check@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-check-fetch@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-check-remote@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-copy@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-copy-remote@.service" \
    "$stage/etc/systemd/system/bbh-backup-node.service" \
    "$stage/etc/systemd/system/bbh-local-datastore-check@.service" \
    "$stage/usr/lib/systemd/system-generators/bbh-local-datastores" \
    "$stage/etc/systemd/system/bbh-guest-internet.service" \
    "$stage/etc/systemd/system/bbh-quorum.service" \
    "$stage/etc/systemd/system/bbh-ha-heartbeat.service" \
    "$stage/etc/systemd/system/bbh-ha-activation.service" \
    "$stage/etc/systemd/system/bbh-ha-activation.timer" \
    "$stage/etc/systemd/system/bbh-ha-failover.service" \
    "$stage/etc/systemd/system/bbh-ha-failover.timer" \
    "$stage/etc/systemd/system/bbh-managed-join.service" \
    "$stage/etc/systemd/system/bbh-managed-join.timer" \
    "$stage/etc/systemd/system/bbh-management-gateway.service" \
    "$stage/etc/systemd/system/bbh-management-gateway.timer" \
    "$stage/etc/systemd/system/bbh-management-gateway.socket" \
    "$stage/etc/systemd/system/bbh-management-gateway@.service" \
    "$stage/etc/systemd/system/bbh-platform-metadata.service" \
    "$stage/etc/systemd/system/bbh-platform-metadata.timer" \
    "$stage/usr/lib/bbhyper/bbhyper-management-gateway" \
    "$stage/etc/tmpfiles.d/bbhyper-disk-import.conf" \
    "$stage/etc/tmpfiles.d/bbhyper-recovery-downloads.conf" \
    "$stage/etc/tmpfiles.d/bbhyper-disk-restore-downloads.conf" \
    "$stage/etc/tmpfiles.d/bbhyper-vm-restore-downloads.conf"
rmdir --ignore-fail-on-non-empty -- "$stage/etc/tmpfiles.d"
rmdir --ignore-fail-on-non-empty -- "$stage/usr/lib/systemd/system-generators" "$stage/usr/lib/systemd"
# The installer, local menu and OpenSSH setup depend on packages delivered by the full ISO.
# Keep the update readable by previously shipped updaters.
rm -- "$stage/etc/default/grub.d/60-bbhyper.cfg" \
    "$stage/etc/issue" \
    "$stage/etc/live/config.conf.d/60-bbhyper.conf" \
    "$stage/etc/ssh/sshd_config.d/60-bbhyper.conf" \
    "$stage/etc/bbhyper/console.dialogrc" \
    "$stage/etc/systemd/system/getty@tty1.service.d/60-bbhyper-console.conf" \
    "$stage/etc/systemd/system/bbh-local-console.service" \
    "$stage/etc/systemd/system/bbh-refresh-management.service" \
    "$stage/etc/systemd/system/bbh-refresh-management.timer" \
    "$stage/etc/systemd/system/bbh-ssh-host-keys.service" \
    "$stage/etc/systemd/system/ssh.service.d/60-bbhyper.conf" \
    "$stage/etc/systemd/system/ssh.socket.d/60-bbhyper.conf" \
    "$stage/usr/lib/bbhyper/bbhyper-console-gui" \
    "$stage/usr/lib/bbhyper/bbhyper-console-ui" \
    "$stage/usr/lib/bbhyper/bbhyper-refresh-management" \
    "$stage/usr/share/plymouth/themes/bbhyper/bbhyper.plymouth" \
    "$stage/usr/share/plymouth/themes/bbhyper/bbhyper.script"
rmdir --ignore-fail-on-non-empty -- "$stage/etc/default/grub.d" "$stage/etc/default" \
    "$stage/etc/live/config.conf.d" "$stage/etc/live" "$stage/etc/systemd/system/getty@tty1.service.d" \
    "$stage/etc/ssh/sshd_config.d" "$stage/etc/ssh" "$stage/etc/systemd/system/ssh.service.d" \
    "$stage/etc/systemd/system/ssh.socket.d" \
    "$stage/usr/share/plymouth/themes/bbhyper" "$stage/usr/share/plymouth/themes" "$stage/usr/share/plymouth"
for binary in bbhyper bbhyper-agent bbhyper-compute bbhyper-release; do
    install -m 0755 "$appliance/$binary" "$stage/usr/lib/bbhyper/$binary"
done
cp -a -- "$appliance/web/." "$stage/usr/share/bbhyper/web/"
test -s "$stage/usr/share/bbhyper/web/index.html"
printf 'BBHyper %s\n' "$version" > "$stage/etc/bbhyper/version"
find "$stage" -type d -exec chmod 0755 {} +
find "$stage" -type f -exec chmod 0644 {} +
chmod 0755 "$stage/usr/lib/bbhyper/bbhyper" "$stage"/usr/lib/bbhyper/bbhyper-*

if [[ -n $(find "$stage" -type l -print -quit) ]]; then
    echo "Release package inputs must consist of regular files and directories." >&2
    exit 1
fi

mkdir -p -- "$output"
package=$(mktemp "$output/.bbhyper-update.XXXXXX")
trap 'rm -f -- "$package"; rm -rf -- "$work"' EXIT
tar --sort=name --mtime="@$epoch" --owner=0 --group=0 --numeric-owner --format=gnu \
    --zstd -cf "$package" -C "$stage" .
chmod 0644 "$package"
mv -T -- "$package" "$output/bbhyper-update-amd64.tar.zst"

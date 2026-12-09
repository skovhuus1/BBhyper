#!/bin/sh
set -eu

test "$(blockdev --getro /dev/disk/by-id/virtio-bbh-ci-existing)" = 1

# Reproduce the account data from the guided screen in this unattended test.
setup=/run/bbhyper-installer
install -d -m 0700 "$setup"
umask 077
IFS= read -r password < /bbh-ci-login
role=all-in-one
if [ -f /bbh-ci-role ]; then role=$(cat /bbh-ci-role); fi
printf '%s\n' "$role" > "$setup/role"
if [ "$role" = all-in-one ]; then
    printf 'bbhyper-ci\n%s' "$password" | /usr/lib/bbhyper-installer/account-seed > "$setup/web-account"
fi
printf 'bbhyper-ci:%s\n' "$password" > "$setup/local-account"
unset password
touch "$setup/guided"
install -m 0600 /bbh-ci-login /target/usr/lib/bbhyper/bbh-ci-login
if [ "$role" != all-in-one ]; then
    install -m 0644 /bbh-ci-role /target/usr/lib/bbhyper/bbh-ci-role
fi
if [ "$role" = backup ]; then
    install -m 0755 /bbh-ci-backup-receiver /target/usr/lib/bbhyper/bbh-ci-backup-receiver
fi
if [ "$role" = quorum ]; then
    install -m 0755 /bbh-ci-quorum-member /target/usr/lib/bbhyper/bbh-ci-quorum-member
fi
umask 022

cp /bbh-ci-test /target/usr/lib/bbhyper/bbh-ci-test
chmod 0755 /target/usr/lib/bbhyper/bbh-ci-test
install -m 0755 /bbh-ci-boot-update /target/usr/lib/bbhyper/bbh-ci-boot-update
if [ -f /bbh-ci-management-recovery ]; then
    install -m 0755 /bbh-ci-management-recovery /target/usr/lib/bbhyper/bbh-ci-management-recovery
fi
install -m 0600 /bbh-ci-boot-package.tar.zst /target/usr/lib/bbhyper/bbh-ci-boot-package.tar.zst
cp /bbh-ci-guest.iso /target/usr/lib/bbhyper/bbh-ci-guest.iso
if [ -f /bbh-ci-lxc ]; then
    install -m 0755 /bbh-ci-lxc /target/usr/lib/bbhyper/bbh-ci-lxc
    install -m 0755 /bbh-ci-lxc-busybox /target/usr/lib/bbhyper/bbh-ci-lxc-busybox
fi
if [ -f /bbh-ci-managed-join ]; then
    install -m 0755 /bbh-ci-managed-join /target/usr/lib/bbhyper/bbh-ci-managed-join
    install -m 0600 /bbh-ci-managed-join-sha /target/usr/lib/bbhyper/bbh-ci-managed-join-sha
fi
if [ -f /bbh-ci-s3-minio ]; then
    install -m 0755 /bbh-ci-s3-minio /target/usr/lib/bbhyper/bbh-ci-s3-minio
    install -m 0755 /bbh-ci-s3-setup /target/usr/lib/bbhyper/bbh-ci-s3-setup
fi
if [ -f /bbh-ci-offsite-disk-restore ]; then
    install -m 0755 /bbh-ci-offsite-disk-restore /target/usr/lib/bbhyper/bbh-ci-offsite-disk-restore
fi
if [ -f /bbh-ci-media ]; then
    cp /bbh-ci-media /target/usr/lib/bbhyper/bbh-ci-media
    chmod 0755 /target/usr/lib/bbhyper/bbh-ci-media
fi
if [ -f /bbh-ci-console ]; then
    cp /bbh-ci-console /target/usr/lib/bbhyper/bbh-ci-console
    chmod 0755 /target/usr/lib/bbhyper/bbh-ci-console
fi
if [ -f /bbh-ci-graphical.iso ]; then
    cp /bbh-ci-graphical.iso /target/usr/lib/bbhyper/bbh-ci-graphical.iso
    chmod 0644 /target/usr/lib/bbhyper/bbh-ci-graphical.iso
fi
if [ -f /bbh-ci-hotplug.iso ]; then
    install -m 0644 /bbh-ci-hotplug.iso /target/usr/lib/bbhyper/bbh-ci-hotplug.iso
    install -m 0644 /bbh-ci-hotplug /target/usr/lib/bbhyper/bbh-ci-hotplug
fi
if [ -f /bbh-ci-filesystem-guest.iso ]; then
    install -m 0644 /bbh-ci-filesystem-guest.iso /target/usr/lib/bbhyper/bbh-ci-filesystem-guest.iso
fi
if [ -f /bbh-ci-filesystem-firmware ]; then
    install -m 0644 /bbh-ci-filesystem-firmware /target/usr/lib/bbhyper/bbh-ci-filesystem-firmware
fi
if [ -f /bbh-ci-filesystem-compute ]; then
    install -m 0755 /bbh-ci-filesystem-compute /target/usr/lib/bbhyper/bbhyper-compute
fi
if [ -f /bbh-ci-filesystem-agent ]; then
    install -m 0755 /bbh-ci-filesystem-agent /target/usr/lib/bbhyper/bbhyper-agent
    install -m 0644 /bbh-ci-agent.service /target/etc/systemd/system/bbh-agent.service
fi
if [ -f /bbh-ci-snapshot-plans ]; then
    install -m 0644 /bbh-ci-snapshot-plans /target/usr/lib/bbhyper/bbh-ci-snapshot-plans
fi
if [ -f /bbh-ci-snapshot-management ]; then
    install -m 0755 /bbh-ci-snapshot-management /target/usr/lib/bbhyper/bbhyper
fi
if [ -f /bbh-ci-snapshot-browser-port ]; then
    install -m 0644 /bbh-ci-snapshot-browser-port /target/usr/lib/bbhyper/bbh-ci-snapshot-browser-port
fi
if [ -f /bbh-ci-snapshot-web.tar.gz ]; then
    tar -xzf /bbh-ci-snapshot-web.tar.gz -C /target/usr/share/bbhyper/web
fi
install -d /target/etc/systemd/system/bbh-state.service.d
cat > /target/etc/systemd/system/bbh-state.service.d/90-ci-console.conf <<'UNIT'
[Service]
StandardOutput=journal+console
StandardError=journal+console
UNIT
cat > /target/etc/systemd/system/bbh-ci-test.service <<'UNIT'
[Unit]
Description=BBHyper isolated installation test
Wants=bbh-web.service
After=bbh-web.service bbh-agent.service ssh.service openvswitch-switch.service bbh-managed-join.timer bbh-backup-node.service

[Service]
Type=oneshot
ExecStart=/usr/lib/bbhyper/bbh-ci-test
StandardOutput=journal+console
StandardError=journal+console

[Install]
WantedBy=multi-user.target
UNIT
if [ -f /bbh-ci-role ]; then
    install -d /target/etc/systemd/system/bbh-ci-test.service.d
    cat > /target/etc/systemd/system/bbh-ci-test.service.d/90-ci-result-port.conf <<'UNIT'
[Service]
StandardOutput=tty
StandardError=inherit
TTYPath=/dev/ttyS1
UNIT
fi
mkdir -p /target/etc/systemd/system/multi-user.target.wants
ln -s ../bbh-ci-test.service /target/etc/systemd/system/multi-user.target.wants/bbh-ci-test.service

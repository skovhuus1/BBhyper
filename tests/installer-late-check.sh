#!/bin/sh
set -eu

test "$(blockdev --getro /dev/disk/by-id/virtio-bbh-ci-existing-storage)" = 1

cp /bbh-ci-test /target/usr/lib/bbhyper/bbh-ci-test
chmod 0755 /target/usr/lib/bbhyper/bbh-ci-test
cp /bbh-ci-guest.iso /target/usr/lib/bbhyper/bbh-ci-guest.iso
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
After=bbh-web.service

[Service]
Type=oneshot
ExecStart=/usr/lib/bbhyper/bbh-ci-test
StandardOutput=journal+console
StandardError=journal+console

[Install]
WantedBy=multi-user.target
UNIT
mkdir -p /target/etc/systemd/system/multi-user.target.wants
ln -s ../bbh-ci-test.service /target/etc/systemd/system/multi-user.target.wants/bbh-ci-test.service

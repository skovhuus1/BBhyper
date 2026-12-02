#!/bin/sh
set -eu

test "$(blockdev --getro /dev/disk/by-id/virtio-bbh-raid-existing)" = 1
root=$(awk '$2 == "/target" && $3 == "xfs" { print $1; exit }' /proc/mounts)
[ -n "$root" ]
node=$(readlink -f "$root")
raid="/sys/class/block/${node##*/}/md"
test "$(cat "$raid/level")" = raid1
test "$(cat "$raid/raid_disks")" = 2
test "$(cat "$raid/degraded")" = 0
test -e "/sys/class/block/${node##*/}/slaves/vda2"
test -e "/sys/class/block/${node##*/}/slaves/vdb2"
attempt=0
while [ "$(cat "$raid/sync_action")" != idle ]; do
    attempt=$((attempt + 1))
    [ "$attempt" -le 240 ]
    sleep 1
done

cat > /target/usr/lib/bbhyper/bbh-ci-raid-boot <<'PROBE'
#!/bin/sh
set -eu
root=$(findmnt -no SOURCE /)
node=$(readlink -f "$root")
raid="/sys/class/block/${node##*/}/md"
test "$(findmnt -no FSTYPE /)" = xfs
test "$(cat "$raid/level")" = raid1
test "$(cat "$raid/degraded")" = 1
if [ -d /sys/firmware/efi ]; then
    test "$(findmnt -no FSTYPE --mountpoint /boot/efi)" = vfat
    test -s /boot/efi/EFI/BOOT/BOOTX64.EFI
fi
echo BBHYPER_DEGRADED_RAID_BOOT_OK
PROBE
chmod 0755 /target/usr/lib/bbhyper/bbh-ci-raid-boot
cat > /target/etc/systemd/system/bbh-ci-raid-boot.service <<'UNIT'
[Unit]
Description=BBHyper isolated RAID fallback test
After=bbh-web.service bbh-raid-efi.service
Wants=bbh-web.service

[Service]
Type=oneshot
ExecStart=/usr/lib/bbhyper/bbh-ci-raid-boot
StandardOutput=journal+console
StandardError=journal+console

[Install]
WantedBy=multi-user.target
UNIT
ln -s ../bbh-ci-raid-boot.service /target/etc/systemd/system/multi-user.target.wants/bbh-ci-raid-boot.service
echo BBHYPER_RAID_INSTALL_OK > /dev/ttyS0

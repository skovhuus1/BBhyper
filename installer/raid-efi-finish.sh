#!/bin/sh
set -eu

plan=/run/bbhyper-installer/raid-plan
[ -f "$plan" ] && [ -d /sys/firmware/efi ] || exit 0
. /usr/lib/bbhyper-installer/guided-raid.sh
read -r primary primary_seq secondary secondary_seq filesystem < "$plan"
test "$primary_seq" = "$(cat "/sys/class/block/${primary##*/}/diskseq")"
test "$secondary_seq" = "$(cat "/sys/class/block/${secondary##*/}/diskseq")"
first_esp=$(raid_partition "$primary" 1)
second_esp=$(raid_partition "$secondary" 1)

active_esp=$(awk '$2 == "/target/boot/efi" && $3 == "vfat" { print $1; exit }' /proc/mounts)
active_esp=$(readlink -f "$active_esp")
case "$active_esp" in
    "$first_esp") backup_esp=$second_esp ;;
    "$second_esp") backup_esp=$first_esp ;;
    *) exit 1 ;;
esac
active_uuid=$(blkid -p -s PART_ENTRY_UUID -o value "$active_esp")
backup_uuid=$(blkid -p -s PART_ENTRY_UUID -o value "$backup_esp")
[ -n "$active_uuid" ] && [ -n "$backup_uuid" ] && [ "$active_uuid" != "$backup_uuid" ]

install -m 0755 /usr/lib/bbhyper-installer/raid-efi /target/usr/lib/bbhyper/bbhyper-raid-efi
printf '%s %s\n' "$active_uuid" "$backup_uuid" > /target/etc/bbhyper/raid-efi.partuuids
in-target /usr/lib/bbhyper/bbhyper-raid-efi sync require-both

# Either member's ESP may be absent on the next boot. Mount the available
# recorded partition through the BBHyper service instead of a fixed fstab row.
awk '!($1 !~ /^#/ && $2 == "/boot/efi")' /target/etc/fstab > /target/etc/fstab.bbh-raid
mv -f /target/etc/fstab.bbh-raid /target/etc/fstab
cat > /target/etc/systemd/system/bbh-raid-efi.service <<'UNIT'
[Unit]
Description=Mount an available BBHyper system EFI partition
ConditionPathExists=/etc/bbhyper/raid-efi.partuuids
After=local-fs.target
Before=apt-daily.service apt-daily-upgrade.service

[Service]
Type=oneshot
ExecStart=/usr/lib/bbhyper/bbhyper-raid-efi mount
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
UNIT
mkdir -p /target/etc/systemd/system/multi-user.target.wants /target/etc/apt/apt.conf.d
ln -sf ../bbh-raid-efi.service /target/etc/systemd/system/multi-user.target.wants/bbh-raid-efi.service
cat > /target/etc/apt/apt.conf.d/90bbhyper-raid-efi <<'APT'
DPkg::Pre-Invoke { "/usr/lib/bbhyper/bbhyper-raid-efi mount"; };
DPkg::Post-Invoke { "/usr/lib/bbhyper/bbhyper-raid-efi sync"; };
APT

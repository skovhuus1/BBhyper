#!/bin/sh
set -eu
umask 077

config=/etc/bbhyper/raid-efi.partuuids
preference=/var/lib/bbhyper/raid-efi-active
mountpoint=/boot/efi
esp_type=c12a7328-f81f-11d2-ba4b-00a0c93ec93b

case "${1:-}" in mount|sync) ;; *) exit 2 ;; esac
exec 9>/run/bbhyper-raid-efi.lock
flock 9

read -r primary secondary < "$config"
for uuid in "$primary" "$secondary"; do
    printf '%s\n' "$uuid" | grep -Eq '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
done
[ "$primary" != "$secondary" ]

resolve_esp() {
    local device
    device=$(readlink -e "/dev/disk/by-partuuid/$1") || return 1
    [ -b "$device" ] || return 1
    [ "$(blkid -p -s PART_ENTRY_TYPE -o value "$device")" = "$esp_type" ] || return 1
    [ "$(blkid -p -s TYPE -o value "$device")" = vfat ] || return 1
    printf '%s\n' "$device"
}

mount_source=$(findmnt -nro SOURCE --mountpoint "$mountpoint" || true)
if [ -z "$mount_source" ]; then
    preferred=$(cat "$preference" 2>/dev/null || true)
    if [ "$preferred" = "$secondary" ]; then
        candidates="$secondary $primary"
    else
        candidates="$primary $secondary"
    fi
    for candidate in $candidates; do
        if device=$(resolve_esp "$candidate") &&
            mount -t vfat -o umask=0077,nodev,nosuid,noexec -- "$device" "$mountpoint"; then
            mount_source=$device
            break
        fi
    done
    if [ -z "$mount_source" ]; then
        echo 'Neither confirmed BBHyper EFI partition can be mounted.' >&2
        exit 1
    fi
fi

mount_source=$(readlink -e "$mount_source")
if primary_device=$(resolve_esp "$primary") && [ "$mount_source" = "$primary_device" ]; then
    active=$primary
    backup=$secondary
elif secondary_device=$(resolve_esp "$secondary") && [ "$mount_source" = "$secondary_device" ]; then
    active=$secondary
    backup=$primary
else
    echo 'The mounted EFI partition does not match the confirmed BBHyper mirror.' >&2
    exit 1
fi

[ "$1" = sync ] || exit 0
test -s "$mountpoint/EFI/BOOT/BOOTX64.EFI"
test -s "$mountpoint/EFI/bbhyper/grubx64.efi"
install -d "$(dirname -- "$preference")"
printf '%s\n' "$active" > "$preference.next"
mv -f -- "$preference.next" "$preference"
if ! destination=$(resolve_esp "$backup"); then
    logger -t bbh-raid-efi 'The other system disk is absent. EFI files will be mirrored when the disk is available during a sync.'
    [ "${2:-}" != require-both ]
    exit
fi

temp=$(mktemp -d /run/bbh-raid-efi.XXXXXX)
cleanup() {
    rm -f -- "$temp.files"
    if findmnt -rn --mountpoint "$temp" >/dev/null; then umount "$temp"; fi
    rmdir "$temp"
}
trap cleanup EXIT
mount -t vfat -o umask=0077,nodev,nosuid,noexec -- "$destination" "$temp"
cd "$mountpoint"
find EFI/BOOT EFI/bbhyper -type f -print > "$temp.files"
while IFS= read -r file; do
    mkdir -p -- "$temp/${file%/*}"
    if ! cmp -s -- "$file" "$temp/$file"; then
        cp -- "$file" "$temp/$file.bbh-next"
        sync -f "$temp/$file.bbh-next"
        mv -f -- "$temp/$file.bbh-next" "$temp/$file"
    fi
done < "$temp.files"
test -s "$temp/EFI/BOOT/BOOTX64.EFI"
test -s "$temp/EFI/bbhyper/grubx64.efi"
sync -f "$temp"

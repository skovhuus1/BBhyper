#!/bin/sh
set -eu

[ "$#" -eq 3 ]
url=$1
expected=$2
boot_mac=$3
installer=/usr/lib/bbhyper-installer
tools="$installer/pxe-tools/busybox"
printf '%s\n' "$url" | "$tools" grep -Eq '^http://[A-Za-z0-9._:-]+/[A-Za-z0-9._/-]+$'
printf '%s\n' "$expected" | "$tools" grep -Eq '^[0-9a-f]{64}$'
if [ -n "$boot_mac" ]; then
    printf '%s\n' "$boot_mac" | "$tools" grep -Eq '^([0-9a-f]{2}:){5}[0-9a-f]{2}$'
fi

for device in /sys/bus/pci/devices/*; do
    [ -r "$device/class" ] || continue
    case "$(cat "$device/class")" in
        0x0200*) modprobe -- "$(cat "$device/modalias")" || true ;;
    esac
done
modprobe loop
modprobe isofs

nic=
attempt=0
while [ "$attempt" -lt 50 ]; do
    for path in /sys/class/net/*; do
        name=${path##*/}
        [ "$name" != lo ] && [ -r "$path/address" ] || continue
        [ -z "$boot_mac" ] || [ "$(cat "$path/address")" = "$boot_mac" ] || continue
        if [ -n "$nic" ]; then
            printf 'BBHyper PXE found multiple interfaces. Specify bbhyper.pxe-mac.\n' >&2
            exit 1
        fi
        nic=$name
    done
    [ -z "$nic" ] || break
    "$tools" sleep 0.1
    attempt=$((attempt + 1))
done
if [ -z "$nic" ]; then
    printf 'BBHyper PXE could not find the boot interface.\n' >&2
    exit 1
fi

"$tools" ifconfig "$nic" up
"$tools" udhcpc -q -n -t 6 -T 2 -i "$nic" -s "$installer/pxe-lease"

umask 077
media=/bbhyper-pxe
mkdir -p "$media" /cdrom
iso="$media/BBHyper-amd64.iso"
partial="$iso.partial"
loop=
attached=false
cleanup() {
    rm -f -- "$partial"
    if "$attached"; then "$tools" umount /cdrom 2>/dev/null || true; fi
    if [ -n "$loop" ]; then
        "$tools" losetup -d "$loop" 2>/dev/null || true
    fi
}
trap cleanup EXIT

"$tools" wget -T 120 -q -O "$partial" "$url"
printf '%s  %s\n' "$expected" "$partial" | "$tools" sha256sum -c
mv -f -- "$partial" "$iso"
device=$("$tools" losetup -f)
"$tools" losetup -r "$device" "$iso"
loop=$device
"$tools" mount -t iso9660 -o ro "$loop" /cdrom
attached=true
test -s /cdrom/live/filesystem.squashfs
printf '%s\n' \
    'd-i cdrom-detect/hybrid boolean true' \
    'd-i apt-setup/disable-cdrom-entries boolean true' |
    debconf-set-selections
attached=false
loop=
printf 'BBHYPER_PXE_INSTALLER_MEDIA_READY\n'

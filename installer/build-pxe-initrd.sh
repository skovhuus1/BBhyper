#!/bin/bash
set -euo pipefail

if [[ $# != 2 ]]; then
    printf 'Usage: %s ISO OUTPUT-INITRD\n' "$0" >&2
    exit 2
fi

iso=$(realpath -- "$1")
output=$(realpath -m -- "$2")
installer=$(cd -- "$(dirname -- "$0")" && pwd -P)
busybox=$(command -v busybox)
program_headers=$(readelf -l "$busybox")
if grep -Fq INTERP <<< "$program_headers"; then
    printf 'PXE preparation requires busybox-static.\n' >&2
    exit 1
fi
applets=$("$busybox" --list)
for applet in grep ifconfig ip losetup mount sha256sum sleep udhcpc umount wget; do
    grep -Fxq "$applet" <<< "$applets"
done

work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
install -d "$work"/{root/usr/lib/modules,packages,overlay/usr/lib/modules}
ln -s usr/lib "$work/root/lib"
xorriso -osirrox on -indev "$iso" -extract /install/initrd.gz "$work/install.gz"
(
    cd -- "$work/root"
    gzip -dc "$work/install.gz" | cpio --quiet -idm --no-absolute-filenames --no-preserve-owner \
        'usr/lib/modules/*' './usr/lib/modules/*'
)
modules=("$work"/root/usr/lib/modules/*)
if [[ ${#modules[@]} != 1 || ! -d ${modules[0]} ]]; then
    printf 'Expected one installer kernel module tree.\n' >&2
    exit 1
fi
kernel=${modules[0]##*/}

xorriso -indev "$iso" -find /pool-udeb -type f -exec echo -- > "$work/package-list"
install -d "$work/overlay/usr/lib/modules/$kernel"
for kind in nic-modules nic-usb-modules loop-modules; do
    matches=()
    while IFS= read -r entry; do
        entry=${entry#\'}
        entry=${entry%\'}
        if [[ $entry == /pool-udeb/* && ${entry##*/} == "$kind-$kernel-di_"*.udeb ]]; then
            matches+=("$entry")
        fi
    done < "$work/package-list"
    if [[ ${#matches[@]} != 1 ]]; then
        printf 'Expected one %s package for installer kernel %s.\n' "$kind" "$kernel" >&2
        exit 1
    fi
    xorriso -osirrox on -indev "$iso" -extract "${matches[0]}" "$work/packages/$kind.udeb"
    dpkg-deb -x "$work/packages/$kind.udeb" "$work/packages/$kind"
    extracted="$work/packages/$kind/usr/lib/modules/$kernel"
    if [[ ! -d $extracted ]]; then extracted="$work/packages/$kind/lib/modules/$kernel"; fi
    test -d "$extracted/kernel"
    cp -a -- "$extracted/kernel" "$work/overlay/usr/lib/modules/$kernel/"
    cp -a -- "$extracted/kernel" "${modules[0]}/"
done
depmod -b "$work/root" "$kernel"
cp -- "${modules[0]}"/modules.{alias,alias.bin,dep,dep.bin,symbols,symbols.bin} "$work/overlay/usr/lib/modules/$kernel/"

install -Dm0755 "$busybox" "$work/overlay/usr/lib/bbhyper-installer/pxe-tools/busybox"
install -Dm0755 "$installer/pxe-lease.sh" "$work/overlay/usr/lib/bbhyper-installer/pxe-lease"
install -Dm0755 "$installer/pxe-media.sh" "$work/overlay/usr/lib/bbhyper-installer/pxe-media"
install -Dm0755 "$installer/pxe-apt.sh" "$work/overlay/usr/lib/apt-setup/generators/39bbhyper-pxe"
install -Dm0644 "$installer/pxe-launch.sh" "$work/overlay/usr/lib/debian-installer.d/S67bbhyper-pxe"
(
    cd -- "$work/overlay"
    find usr -print0 | cpio --quiet --null -o -H newc | gzip -n -1
) >> "$work/install.gz"
install -m 0644 "$work/install.gz" "$output"

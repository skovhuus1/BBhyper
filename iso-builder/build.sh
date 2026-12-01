#!/bin/bash
set -euo pipefail
umask 022

if [[ $(id -u) != 0 || $(uname -m) != x86_64 || $# != 2 ]]; then
    echo "Build on amd64 Debian as root with the appliance artifacts and an output directory." >&2
    exit 2
fi

root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
appliance=$(realpath -- "$1")
output=$(realpath -m -- "$2")
version=${BBHYPER_VERSION:-0.1.0}
for file in bbhyper bbhyper-agent bbhyper-compute bbhyper-release web/index.html; do
    test -s "$appliance/$file"
done

work=$(mktemp -d)
trap 'cd -- "$work"; lb clean >/dev/null 2>&1 || true; cd /; rm -rf -- "$work"' EXIT
cd -- "$work"

lb config \
    --mode debian --distribution trixie --architecture amd64 \
    --binary-image iso-hybrid --bootloaders "syslinux grub-efi" \
    --debian-installer live --debian-installer-distribution trixie \
    --debian-installer-gui false \
    --mirror-bootstrap https://deb.debian.org/debian/ \
    --mirror-chroot-security https://security.debian.org/debian-security/ \
    --mirror-debian-installer https://deb.debian.org/debian/ \
    --archive-areas "main non-free-firmware" --firmware-binary true --firmware-chroot true \
    --apt-recommends false --apt-source-archives false --memtest none \
    --iso-volume BBHYPER --iso-application BBHyper --iso-publisher BBHyper \
    --bootappend-live "boot=live console=tty0 console=ttyS0,115200" \
    --bootappend-install "apt-setup/use_mirror=false"

install -d config/includes.chroot/usr/lib/bbhyper config/includes.chroot/usr/share/bbhyper/web config/hooks/normal
cp -a -- "$root/host-os/rootfs/." config/includes.chroot/
cp -a -- "$appliance/web/." config/includes.chroot/usr/share/bbhyper/web/
for file in bbhyper bbhyper-agent bbhyper-compute bbhyper-release; do
    install -m 0755 "$appliance/$file" "config/includes.chroot/usr/lib/bbhyper/$file"
done
printf 'BBHyper %s\n' "$version" > config/includes.chroot/etc/bbhyper/version
find config/includes.chroot -type d -exec chmod 0755 {} +
find config/includes.chroot -type f -exec chmod 0644 {} +
chmod 0755 config/includes.chroot/usr/lib/bbhyper/bbhyper config/includes.chroot/usr/lib/bbhyper/bbhyper-*
install -m 0755 "$root/host-os/prepare.hook.chroot" config/hooks/normal/0900-bbhyper.hook.chroot
install -Dm0644 "$root/host-os/packages.list.chroot" config/package-lists/bbhyper.list.chroot
install -Dm0644 "$root/installer/preseed.cfg" config/includes.installer/preseed.cfg
install -Dm0644 "$root/installer/storage.templates" config/includes.installer/usr/share/bbhyper-installer/storage.templates
install -Dm0755 "$root/installer/storage-preflight.sh" config/includes.installer/usr/lib/partman/init.d/15bbh_storage_preflight

lb build

shopt -s nullglob
images=(*.iso)
[[ ${#images[@]} == 1 ]]
boot=$(xorriso -indev "${images[0]}" -report_el_torito plain 2>&1)
grep -q 'BIOS' <<< "$boot"
grep -q 'UEFI' <<< "$boot"
xorriso -osirrox on -indev "${images[0]}" -extract /install/initrd.gz "$work/final-installer-initrd.gz"
install -d "$work/installed-initrd-files"
installer_hook=usr/lib/partman/init.d/15bbh_storage_preflight
installer_templates=usr/share/bbhyper-installer/storage.templates
(
    cd -- "$work/installed-initrd-files"
    gzip -dc "$work/final-installer-initrd.gz" |
        cpio --extract --make-directories --no-absolute-filenames --quiet \
            "$installer_hook" "./$installer_hook" "$installer_templates" "./$installer_templates"
    if [[ ! -x $installer_hook ]] || ! cmp --silent "$installer_hook" "$root/installer/storage-preflight.sh" ||
        ! cmp --silent "$installer_templates" "$root/installer/storage.templates"; then
        printf 'The ISO installer initramfs does not contain the expected executable storage check and templates.\n' >&2
        exit 1
    fi
)
xorriso -osirrox on -indev "${images[0]}" -extract /live/filesystem.squashfs "$work/final-rootfs.squashfs"
root_listing=$(LC_ALL=C unsquashfs -lln -max-depth 2 "$work/final-rootfs.squashfs")
for path in / /etc /usr /usr/lib /usr/share; do
    if ! awk -v path="squashfs-root${path%/}" '
        $1 == "drwxr-xr-x" && $2 == "0/0" && $NF == path { found = 1 }
        END { exit !found }
    ' <<< "$root_listing"; then
        printf 'The ISO directory %s must have owner 0:0 and mode 0755.\n' "$path" >&2
        exit 1
    fi
done
mkdir -p -- "$output"
install -m 0644 "${images[0]}" "$output/.BBHyper-amd64.iso.partial"
mv -T -- "$output/.BBHyper-amd64.iso.partial" "$output/BBHyper-amd64.iso"
(cd -- "$output" && sha256sum BBHyper-amd64.iso > SHA256SUMS)

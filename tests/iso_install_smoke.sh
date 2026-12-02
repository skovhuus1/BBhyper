#!/bin/bash
set -euo pipefail

image=$(realpath -- "$1")
test -s "$image"
cache_probe=${2:-}
console_probe=${3:-}
graphical_guest=${4:-}
tests=$(cd -- "$(dirname -- "$0")" && pwd -P)
source "$tests/boot-media.sh"
work=$(mktemp -d)
pid=
cleanup() {
    if [[ -n $pid ]]; then
        kill "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
    fi
    close_media "$work"
}
trap cleanup EXIT

mount_media "$image" "$work/media"
kernel=$(boot_file "$work/media/install/vmlinuz")
initrd=$(boot_file "$work/media/install/initrd.gz")
cp -- "$initrd" "$work/initrd"

mkdir "$work/overlay"
install -m 0755 "$tests/installer-late-check.sh" "$work/overlay/bbh-ci-install-check"
install -m 0755 "$tests/installed-appliance.sh" "$work/overlay/bbh-ci-test"
install -m 0600 "$tests/installer-preseed.cfg" "$work/overlay/preseed.cfg"
overlay=(preseed.cfg bbh-ci-install-check bbh-ci-test bbh-ci-guest.iso)
if [[ -n $cache_probe ]]; then
    install -m 0755 -- "$cache_probe" "$work/overlay/bbh-ci-media"
    overlay+=(bbh-ci-media)
fi
if [[ -n $console_probe ]]; then
    install -m 0755 -- "$console_probe" "$work/overlay/bbh-ci-console"
    overlay+=(bbh-ci-console)
fi
if [[ -n $graphical_guest ]]; then
    install -m 0644 -- "$graphical_guest" "$work/overlay/bbh-ci-graphical.iso"
    overlay+=(bbh-ci-graphical.iso)
fi
mkdir "$work/guest-probe"
as --32 -o "$work/serial-boot.o" "$tests/../compute-engine/testdata/serial-boot.S"
objcopy -O binary -j .text "$work/serial-boot.o" "$work/guest-probe/boot.img"
xorriso -as mkisofs -quiet -o "$work/overlay/bbh-ci-guest.iso" -b boot.img -no-emul-boot -boot-load-size 4 "$work/guest-probe"
password=$(openssl rand -hex 32)
hash=$(openssl passwd -6 -stdin <<< "$password")
unset password
printf 'd-i passwd/user-password-crypted password %s\n' "$hash" >> "$work/overlay/preseed.cfg"
unset hash
(cd -- "$work/overlay" && printf '%s\n' "${overlay[@]}" | cpio --quiet -o -H newc | gzip -n) >> "$work/initrd"
qemu-img create -f qcow2 "$work/empty-system.qcow2" 14G >/dev/null
mkdir "$work/existing-storage-files"
printf 'BBHyper existing storage preservation check\n' > "$work/existing-storage-files/existing-data"
truncate -s 64M "$work/existing-storage.raw"
mkfs.ext4 -q -F -d "$work/existing-storage-files" -L BBH_EXISTING "$work/existing-storage.raw"
existing_storage_sha=$(sha256sum "$work/existing-storage.raw")

acceleration=tcg
if [[ -r /dev/kvm && -w /dev/kvm ]]; then
    acceleration=kvm
fi
# VirtIO block devices expose at most 20 bytes of each serial to the installer.
common=(-machine q35 -accel "$acceleration" -m 2048 -smp 2 -nic none -vga std -display none -monitor none -no-reboot
    -drive "file=$work/empty-system.qcow2,if=none,format=qcow2,id=systemdisk"
    -device virtio-blk-pci,drive=systemdisk,serial=bbh-ci-install,bootindex=1)
if [[ $acceleration == kvm ]]; then
    common+=(-cpu host)
fi

if ! timeout 780 qemu-system-x86_64 "${common[@]}" -serial "file:$work/install.log" -cdrom "$image" \
    -drive "file=$work/existing-storage.raw,if=none,format=raw,id=existingstorage" \
    -device virtio-blk-pci,drive=existingstorage,serial=bbh-ci-existing \
    -kernel "$kernel" -initrd "$work/initrd" -append 'auto=true priority=critical console=ttyS0,115200'; then
    tail -100 "$work/install.log" >&2
    exit 1
fi
if [[ $(sha256sum "$work/existing-storage.raw") != "$existing_storage_sha" ]]; then
    echo 'The secondary disk changed during BBHyper installation.' >&2
    exit 1
fi
echo 'BBHYPER_EXISTING_STORAGE_PRESERVED'

qemu-system-x86_64 "${common[@]}" -serial "file:$work/installed.log" -boot c &
pid=$!
for ((waited=0; waited<320; waited+=2)); do
    if grep -Fq 'BBHYPER_INSTALLED_SMOKE_OK' "$work/installed.log" 2>/dev/null; then
        echo "BBHyper was installed and the installed appliance passed HTTPS, local enrollment, VM creation and restart checks."
        grep -F 'BBHYPER_VM_JOB_OK' "$work/installed.log"
        grep -F 'BBHYPER_CATALOG_VM_OK' "$work/installed.log"
        grep -F 'BBHYPER_PORT_GROUP_LIFECYCLE_API_OK' "$work/installed.log"
        grep -F 'BBHYPER_VXLAN_AGENT_API_OK' "$work/installed.log"
        grep -F 'BBHYPER_FINISH_INSTALLATION_OK' "$work/installed.log"
        grep -F 'BBHYPER_HOST_SSH_ACCESS_OK' "$work/installed.log"
        grep -F 'BBHYPER_FIRST_ADMIN_OK' "$work/installed.log"
        grep -F 'BBHYPER_LOCAL_GUI_OK' "$work/installed.log"
        if [[ $acceleration == kvm ]]; then
            grep -F 'BBHYPER_CATALOG_VM_SOFTWARE_BOOT_OK' "$work/installed.log"
        fi
        if [[ -n $console_probe ]]; then
            grep -F 'BBHYPER_METRIC_HISTORY_OK' "$work/installed.log"
        fi
        if [[ -n $console_probe && $acceleration == kvm ]]; then
            grep -F 'BBHYPER_SERIAL_CONSOLE_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_CRASH_ALERT_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_POWER_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_EDIT_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_DISK_RESIZE_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_DISK_LIMITS_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_THIN_STORAGE_OK' "$work/installed.log"
            grep -F 'BBHYPER_EXTERNAL_ISO_LIBRARY_OK' "$work/installed.log"
            grep -F 'BBHYPER_PERMANENT_ISO_UPLOAD_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_DELETE_OK' "$work/installed.log"
            if [[ -n $graphical_guest ]]; then
                grep -F 'BBHYPER_GRAPHICAL_CONSOLE_OK' "$work/installed.log"
                grep -F 'BBHYPER_VM_GRACEFUL_SHUTDOWN_OK' "$work/installed.log"
            fi
        fi
        if [[ -n $cache_probe ]]; then
            grep -F 'BBHYPER_ISO_CACHE_CLEANUP_OK' "$work/installed.log"
            grep -F 'BBHYPER_ISO_CACHE_PIN_OK' "$work/installed.log"
        fi
        exit 0
    fi
    if grep -Fq 'BBHYPER_INSTALLED_SMOKE_FAILED' "$work/installed.log" 2>/dev/null; then
        break
    fi
    if ! kill -0 "$pid" 2>/dev/null; then
        break
    fi
    sleep 2
done
tail -120 "$work/installed.log" >&2
exit 1

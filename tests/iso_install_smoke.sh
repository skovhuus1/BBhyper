#!/bin/bash
set -euo pipefail

image=$(realpath -- "$1")
test -s "$image"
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
installer_paths=()
for candidate in "$work/media"/install*/vmlinuz; do
    if [[ -f $candidate && ! -L $candidate ]]; then
        installer_paths+=("$candidate")
    fi
done
if ((${#installer_paths[@]} != 1)); then
    echo "Expected a unique Debian Installer kernel." >&2
    ls -l -- "$work/media" >&2
    exit 1
fi
kernel=${installer_paths[0]}
initrd=$(one_media_file "${kernel%/*}" 'initrd*')
cp -- "$initrd" "$work/initrd"

mkdir "$work/overlay"
install -m 0755 "$tests/installer-late-check.sh" "$work/overlay/bbh-ci-install-check"
install -m 0755 "$tests/installed-appliance.sh" "$work/overlay/bbh-ci-test"
install -m 0600 "$tests/installer-preseed.cfg" "$work/overlay/preseed.cfg"
password=$(openssl rand -hex 32)
hash=$(openssl passwd -6 -stdin <<< "$password")
unset password
printf 'd-i passwd/user-password-crypted password %s\n' "$hash" >> "$work/overlay/preseed.cfg"
unset hash
(cd -- "$work/overlay" && printf '%s\n' preseed.cfg bbh-ci-install-check bbh-ci-test | cpio --quiet -o -H newc | gzip -n) >> "$work/initrd"
qemu-img create -f qcow2 "$work/empty-system.qcow2" 14G >/dev/null

acceleration=tcg
if [[ -r /dev/kvm && -w /dev/kvm ]]; then
    acceleration=kvm
fi
common=(-machine q35 -accel "$acceleration" -m 2048 -smp 2 -nic none -display none -monitor none -no-reboot
    -drive "file=$work/empty-system.qcow2,if=virtio,format=qcow2")

if ! timeout 780 qemu-system-x86_64 "${common[@]}" -serial "file:$work/install.log" -cdrom "$image" \
    -kernel "$kernel" -initrd "$work/initrd" -append 'auto=true priority=critical console=ttyS0,115200'; then
    tail -100 "$work/install.log" >&2
    exit 1
fi

qemu-system-x86_64 "${common[@]}" -serial "file:$work/installed.log" -boot c &
pid=$!
for ((waited=0; waited<240; waited+=2)); do
    if grep -Fq 'BBHYPER_INSTALLED_SMOKE_OK' "$work/installed.log" 2>/dev/null; then
        echo "BBHyper was installed and the installed appliance passed HTTPS, local enrollment and restart checks."
        exit 0
    fi
    if ! kill -0 "$pid" 2>/dev/null; then
        break
    fi
    sleep 2
done
tail -120 "$work/installed.log" >&2
exit 1

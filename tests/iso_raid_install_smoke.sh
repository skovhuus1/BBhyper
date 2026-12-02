#!/bin/bash
set -euo pipefail

image=$(realpath -- "$1")
mode=$2

if [[ $mode == both ]]; then
    available_memory=$(awk '$1 == "MemAvailable:" { print $2; exit }' /proc/meminfo)
    available_disk=$(df -Pk -- "${TMPDIR:-/tmp}" | awk 'NR == 2 { print $4 }')
    if (( $(nproc) >= 4 && available_memory >= 7 * 1024 * 1024 && available_disk >= 12 * 1024 * 1024 )); then
        logs=$(mktemp -d)
        trap 'rm -rf -- "$logs"' EXIT
        echo 'Running the BIOS and UEFI RAID checks in parallel.'
        bash "$0" "$image" bios > "$logs/bios.log" 2>&1 &
        bios_pid=$!
        bash "$0" "$image" uefi > "$logs/uefi.log" 2>&1 &
        uefi_pid=$!
        result=0
        wait "$bios_pid" || result=1
        wait "$uefi_pid" || result=1
        for firmware_mode in bios uefi; do
            printf '\nRAID check with %s\n' "$firmware_mode"
            cat -- "$logs/$firmware_mode.log"
        done
        exit "$result"
    fi

    echo 'Running the BIOS and UEFI RAID checks sequentially on this runner.'
    result=0
    bash "$0" "$image" bios || result=1
    bash "$0" "$image" uefi || result=1
    exit "$result"
fi

case "$mode" in bios|uefi) ;; *) exit 2 ;; esac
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
install -m 0755 "$tests/installer-raid-late-check.sh" "$work/overlay/bbh-ci-raid"
logging_hook=usr/lib/debian-installer.d/S69bbhyper-ci-storage-log
mkdir -p "$work/overlay/$(dirname "$logging_hook")"
cat > "$work/overlay/$logging_hook" <<'HOOK'
# Sourced inside the isolated installer only. Keep the system log off the UI serial port.
(
    while [ ! -f /var/log/syslog ]; do sleep 1; done
    tail -n +1 -f /var/log/syslog
) < /dev/null > /dev/ttyS1 2> /dev/null &
HOOK
cat "$tests/../installer/preseed.cfg" > "$work/overlay/preseed.cfg"
cat >> "$work/overlay/preseed.cfg" <<'PRESEED'
d-i hw-detect/load_firmware boolean false
d-i debian-installer/add-kernel-opts string console=tty0 console=ttyS0,115200
d-i cdrom-detect/eject boolean false
d-i debian-installer/exit/poweroff boolean true
d-i preseed/late_command string /bin/sh /bbh-ci-raid
PRESEED
(cd "$work/overlay" && printf '%s\n' preseed.cfg bbh-ci-raid "$logging_hook" |
    cpio --quiet -o -H newc | gzip -n) >> "$work/initrd"
qemu-img create -f qcow2 "$work/first.qcow2" 14G >/dev/null
qemu-img create -f qcow2 "$work/second.qcow2" 14G >/dev/null
truncate -s 64M "$work/existing.raw"
mkfs.ext4 -q -F -L BBH_EXISTING "$work/existing.raw"
sha256sum "$work/existing.raw" > "$work/existing.sha"

configure_firmware() {
    firmware=()
    if [[ $mode == uefi ]]; then
        cp /usr/share/OVMF/OVMF_VARS_4M.fd "$work/$1-vars.fd"
        firmware=(-drive if=pflash,format=raw,readonly=on,file=/usr/share/OVMF/OVMF_CODE_4M.fd
            -drive "if=pflash,format=raw,file=$work/$1-vars.fd")
    fi
}

common=(-machine q35 -accel kvm -cpu host -smp 2 -m 2560 -nic none -display none -monitor none -no-reboot)
# RAID synchronization writes zeros across idle blocks. Keep the disposable
# QCOW2 files sparse while reading back the same guest-visible bytes.
sparse_drive=discard=unmap,detect-zeroes=unmap
configure_firmware installer
qemu-system-x86_64 "${common[@]}" "${firmware[@]}" \
    -chardev "socket,id=console,path=$work/console.sock,server=on,wait=off,logfile=$work/installer.log" -serial chardev:console \
    -serial "file:$work/storage.log" \
    -drive "file=$work/first.qcow2,if=none,format=qcow2,id=first,$sparse_drive" -device virtio-blk-pci,drive=first,serial=bbh-raid-first \
    -drive "file=$work/second.qcow2,if=none,format=qcow2,id=second,$sparse_drive" -device virtio-blk-pci,drive=second,serial=bbh-raid-second \
    -drive "file=$work/existing.raw,if=none,format=raw,id=existing" -device virtio-blk-pci,drive=existing,serial=bbh-raid-existing \
    -cdrom "$image" -kernel "$kernel" -initrd "$work/initrd" \
    -append 'bbhyper.guided=1 priority=critical console=ttyS0,115200 TERM=vt102' &
pid=$!
if ! python3 "$tests/installer-raid-guide.py" "$work"; then
    awk '/partman|mdadm|grub-installer|bbh-storage/ {print}' "$work/storage.log" | tail -80 >&2
    tail -c 10000 "$work/installer.log" >&2
    exit 1
fi
for ((waited = 0; waited < 120; waited += 1)); do
    kill -0 "$pid" 2>/dev/null || break
    sleep 1
done
if kill -0 "$pid" 2>/dev/null; then
    tail -c 10000 "$work/installer.log" >&2
    exit 1
fi
wait "$pid"
pid=
sha256sum --check "$work/existing.sha"

for member in first second; do
    configure_firmware "$member"
    qemu-system-x86_64 "${common[@]}" "${firmware[@]}" -snapshot -serial "file:$work/$member.log" -boot c \
        -drive "file=$work/$member.qcow2,if=none,format=qcow2,id=member" \
        -device "virtio-blk-pci,drive=member,serial=bbh-raid-$member" &
    pid=$!
    for ((waited = 0; waited < 160; waited += 1)); do
        grep -Fq BBHYPER_DEGRADED_RAID_BOOT_OK "$work/$member.log" && break
        kill -0 "$pid" 2>/dev/null || break
        sleep 1
    done
    if ! grep -Fq BBHYPER_DEGRADED_RAID_BOOT_OK "$work/$member.log"; then
        tail -100 "$work/$member.log" >&2
        exit 1
    fi
    echo "$mode $member BBHYPER_DEGRADED_RAID_BOOT_OK"
    kill "$pid"
    wait "$pid" || true
    pid=
done

#!/bin/bash
set -euo pipefail

output=$1
tests=$(cd -- "$(dirname -- "$0")" && pwd -P)
source "$tests/boot-media.sh"
temp=$(mktemp -d)
trap 'close_media "$temp"' EXIT

kernel="/boot/vmlinuz-$(uname -r)"
modules=()
input_modules=(atkbd evdev hid_generic usbhid xhci_pci)
if [[ -n ${BBHYPER_TEST_KERNEL_ROOT:-} ]]; then
    kernel="$BBHYPER_TEST_KERNEL_ROOT/boot/vmlinuz-${BBHYPER_TEST_KERNEL_RELEASE:?}"
    modules=(--dirname "$BBHYPER_TEST_KERNEL_ROOT" --set-version "$BBHYPER_TEST_KERNEL_RELEASE")
fi
if [[ $# == 2 ]]; then
    mount_media "$(realpath -- "$2")" "$temp/media"
    kernel=$(boot_file "$temp/media/live/vmlinuz")
    root_image=$(boot_file "$temp/media/live/filesystem.squashfs")
    module_root="$temp/modules-root"
    unsquashfs -no-progress -no-xattrs -processors 2 -d "$module_root" "$root_image" usr/lib/modules
    shopt -s nullglob
    module_indexes=("$module_root"/usr/lib/modules/*/modules.dep.bin)
    if [[ ${#module_indexes[@]} != 1 ]]; then
        printf 'The appliance must contain one indexed Linux module tree.\n' >&2
        exit 1
    fi
    ln -s usr/lib "$module_root/lib"
    release=$(basename -- "$(dirname -- "${module_indexes[0]}")")
    modules=(--dirname "$module_root" --set-version "$release")
    input_modules+=(button virtio_pci virtio_blk)
    printf 'Preparing graphical guest with appliance kernel %s.\n' "$release"
fi

root="$temp/initramfs"
boot="$temp/iso/boot"
mkdir -p "$root"/{bin,dev,etc,lib/modules,proc,sys} "$boot/grub"
mknod -m 0600 "$root/dev/console" c 5 1
mknod -m 0666 "$root/dev/null" c 1 3
install -m 0755 /usr/bin/busybox "$root/bin/busybox"
if [[ ${BBHYPER_TEST_NIC_HOTPLUG:-0} == 1 ]]; then
    input_modules=(virtio_pci virtio_net)
    touch "$root/etc/measure-network"
elif [[ ${BBHYPER_TEST_CPU_HOTPLUG:-0} == 1 ]]; then
    input_modules=()
    touch "$root/etc/measure-hardware-hotplug"
elif [[ ${BBHYPER_TEST_DATA_DISK_HOTPLUG:-0} == 1 ]]; then
    input_modules=(virtio_pci virtio_net virtio_scsi sd_mod)
    touch "$root/etc/measure-data-disk-hotplug"
else
    cc -O2 -Wall -Wextra -Werror -static -o "$root/bin/check-input" "$tests/fixtures/guest-console.c"
fi
if [[ ${BBHYPER_TEST_DISK_LIMITS:-0} == 1 ]]; then
    cc -O2 -Wall -Wextra -Werror -static -o "$root/bin/disk-io" "$tests/fixtures/guest-disk-io.c"
fi
if [[ ${BBHYPER_TEST_NESTED:-0} == 1 ]]; then
    if grep -qw vmx /proc/cpuinfo; then
        input_modules+=(kvm_intel)
    elif grep -qw svm /proc/cpuinfo; then
        input_modules+=(kvm_amd)
    else
        printf 'The build host has no VMX or SVM CPU flag.\n' >&2
        exit 1
    fi
    cc -O2 -Wall -Wextra -Werror -static -o "$root/bin/nested-kvm" "$tests/fixtures/guest-nested-kvm.c"
fi
if [[ ${BBHYPER_TEST_MEMORY_BALLOON:-0} == 1 ]]; then
    input_modules+=(virtio_balloon)
    if [[ $# != 2 ]]; then input_modules+=(virtio_pci); fi
    touch "$root/etc/measure-memory"
fi

{
    for module in "${input_modules[@]}"; do
        modprobe "${modules[@]}" --show-depends "$module"
    done
} | awk '$1 == "insmod" && !seen[$2]++ {print $2}' > "$temp/modules"
touch "$root/etc/load-input"
while IFS= read -r source; do
    module=$(basename "$source")
    case "$module" in
        *.zst) module=${module%.zst}; zstd -qdc "$source" > "$root/lib/modules/$module" ;;
        *.xz)  module=${module%.xz}; xz -dc "$source" > "$root/lib/modules/$module" ;;
        *.gz)  module=${module%.gz}; gzip -dc "$source" > "$root/lib/modules/$module" ;;
        *)     cp "$source" "$root/lib/modules/$module" ;;
    esac
    printf '/bin/busybox insmod /lib/modules/%s\n' "$module" >> "$root/etc/load-input"
done < "$temp/modules"

cat > "$root/init" <<'EOF'
#!/bin/busybox sh
set -eu
/bin/busybox mount -t proc proc /proc
/bin/busybox mount -t sysfs sys /sys
/bin/busybox mount -t devtmpfs dev /dev
exec > /dev/ttyS0 2>&1
printf 'BBHYPER_GRAPHICAL_VM_BOOT\n'
if [ -x /bin/nested-kvm ]; then
    if ! /bin/busybox grep -Eq '^flags.* (svm|vmx)( |$)' /proc/cpuinfo; then
        result=BBHYPER_NESTED_CPU_HIDDEN
    elif ( . /etc/load-input && /bin/nested-kvm ); then
        result=BBHYPER_NESTED_KVM_EXECUTED
    else
        result=BBHYPER_NESTED_KVM_FAILED
    fi
    while true; do
        printf '%s\n' "$result"
        /bin/busybox sleep 1
    done
fi
. /etc/load-input
probe_hardware() {
    for path in /sys/devices/system/cpu/cpu[0-9]*/online; do
        if [ -f "$path" ]; then
            read -r online < "$path"
            if [ "$online" = 0 ]; then printf '1\n' > "$path"; fi
        fi
    done
    read -r online < /sys/devices/system/cpu/online
    printf 'BBHYPER_HOTPLUG_CPUS %s %s\n' "$boot" "$online"
    total=$(/bin/busybox awk '/^MemTotal:/ {print $2; exit}' /proc/meminfo)
    printf 'BBHYPER_MEMORY %s %s\n' "$boot" "$total"
}
probe_network() {
    printf 'BBH_HOTPLUG_PROBE %s' "$boot"
    for interface in /sys/class/net/*/address; do
        read -r mac < "$interface"
        printf ' %s' "$mac"
    done
    printf '\n'
}
if [ -f /etc/measure-data-disk-hotplug ]; then
    read -r boot < /proc/sys/kernel/random/boot_id
    profile=BBH_PROFILE_STANDARD
    if /bin/busybox grep -qw sse4_2 /proc/cpuinfo && /bin/busybox grep -qw popcnt /proc/cpuinfo; then
        profile=BBH_PROFILE_MODERN
    fi
    resize_probe=0
    if /bin/busybox grep -qw bbh_data_growth=1 /proc/cmdline; then
        resize_probe=1
    fi
    probe_disk() {
        device=$1
        marker=$2
        prefix=$3
        sector=${4:-0}
        [ -b "$device" ] || return 0
        data=$(/bin/busybox dd if="$device" bs=512 skip="$sector" count=1 2>/dev/null |
            /bin/busybox head -c 20 | /bin/busybox tr -d '\000')
        if [ "$data" = "$marker" ]; then
            printf '%s_PRESENT %s\n' "$prefix" "$boot"
        elif [ -z "$data" ]; then
            if printf '%s' "$marker" | /bin/busybox dd of="$device" bs=512 seek="$sector" count=1 conv=sync,notrunc 2>/dev/null; then
                /bin/busybox sync
                printf '%s_WRITTEN %s\n' "$prefix" "$boot"
            fi
        fi
    }
    disk_for_slot() {
        for block in /sys/class/scsi_device/*:0:"$1":0/device/block/sd*; do
            if [ -e "$block" ]; then
                printf '/dev/%s\n' "${block##*/}"
                break
            fi
        done
    }
    while true; do
        printf '%s %s\n' "$profile" "$boot"
        first=$(disk_for_slot 1)
        second=$(disk_for_slot 2)
        if [ ! -b "$first" ]; then
            printf 'BBH_DISK_WAITING %s\n' "$boot"
        fi
        probe_disk "$first" 'BBHyper data disk OK' BBH_DISK_DATA
        probe_disk "$second" 'BBHyper next disk OK' BBH_DISK_SECOND
        first_sys="/sys/class/block/${first##*/}"
        if [ "$resize_probe" -eq 1 ] && [ -b "$first" ] && [ -r "$first_sys/size" ]; then
            read -r sectors < "$first_sys/size"
            if [ "$sectors" -eq 4194304 ]; then
                probe_disk "$first" 'BBHyper grown blk OK' BBH_DISK_GROWTH 2097152
            else
                printf '1\n' > "$first_sys/device/rescan"
            fi
        fi
        probe_hardware
        probe_network
        /bin/busybox sleep 0.3
    done
fi
if [ -f /etc/measure-hardware-hotplug ]; then
    read -r boot < /proc/sys/kernel/random/boot_id
    while true; do
        probe_hardware
        /bin/busybox sleep 0.3
    done
fi
if [ -f /etc/measure-network ]; then
    read -r boot < /proc/sys/kernel/random/boot_id
    while true; do
        probe_network
        /bin/busybox sleep 0.3
    done
fi
if [ -f /etc/measure-memory ]; then
    boot=$(/bin/busybox cat /proc/sys/kernel/random/boot_id)
    while true; do
        available=$(/bin/busybox awk '/^MemTotal:/ {print $2; exit}' /proc/meminfo)
        printf 'BBHYPER_MEMORY %s %s\n' "$boot" "$available"
        /bin/busybox sleep 1
    done
fi
if [ -x /bin/disk-io ]; then
    exec /bin/disk-io
fi
if [ -b /dev/vda ]; then
    (
        marker=bbhyper-guest-data-before-resize
        printf '%s' "$marker" | /bin/busybox dd of=/dev/vda bs=512 seek=2048 conv=notrunc 2>/dev/null
        /bin/busybox sync
        while [ "$(/bin/busybox cat /sys/class/block/vda/size)" -eq 2097152 ]; do
            printf 'BBHYPER_GUEST_DISK_READY\n'
            /bin/busybox sleep 1
        done
        [ "$(/bin/busybox cat /sys/class/block/vda/size)" -eq 4194304 ]
        saved=$(/bin/busybox dd if=/dev/vda bs=512 skip=2048 count=1 2>/dev/null | /bin/busybox head -c "${#marker}")
        [ "$saved" = "$marker" ]
        printf '%s' "$marker" | /bin/busybox dd of=/dev/vda bs=512 seek=3145728 conv=notrunc 2>/dev/null
        /bin/busybox sync
        grown=$(/bin/busybox dd if=/dev/vda bs=512 skip=3145728 count=1 2>/dev/null | /bin/busybox head -c "${#marker}")
        [ "$grown" = "$marker" ]
        printf 'BBHYPER_GUEST_DISK_GROWTH_VERIFIED\n'
    ) &
fi
if [ -c /dev/tty0 ]; then
    printf '\nBBHyper graphical console test guest\n' > /dev/tty0
fi
exec /bin/check-input
EOF
chmod +x "$root/init"
(cd "$root" && find . -print0 | cpio --null -o -H newc --quiet | gzip -1) > "$boot/guest.img"
install -m 0644 "$kernel" "$boot/vmlinuz"
if [[ $output != *.iso && ( ${BBHYPER_TEST_NIC_HOTPLUG:-0} == 1 || ${BBHYPER_TEST_CPU_HOTPLUG:-0} == 1 || ${BBHYPER_TEST_DATA_DISK_HOTPLUG:-0} == 1 ) ]]; then
    mkdir -p "$output"
    install -m 0644 "$boot/vmlinuz" "$boot/guest.img" "$output"
    exit 0
fi
cat > "$boot/grub/grub.cfg" <<'EOF'
set timeout=0
set default=0
serial --unit=0 --speed=115200
terminal_output console serial
menuentry "BBHyper guest console probe" {
    echo 'BBHYPER_GRAPHICAL_GRUB_LOADING_KERNEL'
    linux /boot/vmlinuz rdinit=/init console=tty0 console=ttyS0,115200n8 earlycon=uart8250,io,0x3f8,115200 loglevel=4 panic=-1
    echo 'BBHYPER_GRAPHICAL_GRUB_LOADING_INITRD'
    initrd /boot/guest.img
    echo 'BBHYPER_GRAPHICAL_GRUB_STARTING_KERNEL'
}
EOF
if [[ ${BBHYPER_TEST_DATA_DISK_HOTPLUG:-0} == 1 ]]; then
    sed -i '/^[[:space:]]*linux /s/$/ memhp_default_state=online/' "$boot/grub/grub.cfg"
fi
grub-mkrescue --directory=/usr/lib/grub/i386-pc --output="$output" "$temp/iso"

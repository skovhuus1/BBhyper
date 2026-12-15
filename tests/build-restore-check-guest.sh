#!/bin/bash
set -euo pipefail

output=$1
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
root="$work/initramfs"
boot="$work/media/boot"
kernel=$(find /boot -maxdepth 1 -type f -name 'vmlinuz-*' -print | sort -V | tail -1)
release=$(basename "$kernel")
release=${release#vmlinuz-}
mkdir -p "$root"/{bin,dev,etc,lib/modules,proc,sys,run,sbin} "$boot/grub"
install -m 0644 /etc/os-release "$root/etc/os-release"
mknod -m 0600 "$root/dev/console" c 5 1
mknod -m 0666 "$root/dev/null" c 1 3

copy_libraries() {
    local binary=$1 dependencies libraries library
    if ! dependencies=$(LC_ALL=C ldd "$binary" 2>&1); then
        if [[ $dependencies == *"not a dynamic executable"* || $dependencies == *"statically linked"* ]]; then
            return 0
        fi
        printf '%s\n' "$dependencies" >&2
        return 1
    fi
    libraries=$(awk '
        $2 == "=>" && $3 == "not" { print $0 > "/dev/stderr"; missing = 1 }
        $1 ~ /^\// { print $1 }
        $3 ~ /^\// { print $3 }
        END { exit missing }
    ' <<< "$dependencies")
    while IFS= read -r library; do
        [[ -n $library ]] && install -Dm0755 "$library" "$root$library"
    done <<< "$libraries"
    return 0
}

busybox=/usr/bin/busybox
install -m 0755 "$busybox" "$root/bin/busybox"
copy_libraries "$busybox"
ln -s busybox "$root/bin/sh"
agent=/usr/sbin/qemu-ga
install -Dm0755 "$agent" "$root$agent"
copy_libraries "$agent"

modules=(virtio_pci virtio_console virtio_net)
grub_options=(--directory=/usr/lib/grub/i386-pc)
if [[ ${BBHYPER_TEST_GUEST_FILESYSTEM:-0} == 1 ]]; then
    modules+=(virtio_blk ext4)
    cat > "$root/etc/mount-test-filesystem" <<'EOF'
/bin/busybox mkdir -p /bbh-data
attempt=0
while [ ! -b /dev/vda ] && [ "$attempt" -lt 50 ]; do
    /bin/busybox sleep 0.1
    attempt=$((attempt + 1))
done
/bin/busybox mount -t ext4 /dev/vda /bbh-data
printf 'before snapshot\n' > /bbh-data/proof
EOF
    cat > "$root/bin/write-test-filesystem" <<'EOF'
#!/bin/sh
set -eu
printf 'after snapshot\n' > /bbh-data/proof
/bin/busybox sync
EOF
    chmod +x "$root/bin/write-test-filesystem"
fi
if [[ ${BBHYPER_TEST_GUEST_FILESYSTEM_FIRMWARE:-0} == 1 ]]; then
    modules+=(efivarfs tpm_tis)
    grub_options=()
    tpm_tool=/usr/bin/tpm2
    tpm_driver=$(ldconfig -p | awk '$1 == "libtss2-tcti-device.so.0" { path=$NF } END { print path }')
    test -n "$tpm_driver"
    install -Dm0755 "$tpm_tool" "$root$tpm_tool"
    install -Dm0755 "$tpm_driver" "$root$tpm_driver"
    copy_libraries "$tpm_tool"
    copy_libraries "$tpm_driver"
    cat > "$root/bin/test-snapshot-firmware" <<'EOF'
#!/bin/sh
set -eu
export TPM2TOOLS_TCTI=device:/dev/tpmrm0
variables=/sys/firmware/efi/efivars
if ! /bin/busybox grep -q ' efivarfs ' /proc/mounts; then
    /bin/busybox mount -t efivarfs efivarfs "$variables"
fi
guid=d056ba20-bc54-470f-9066-0180c10ffab2
before="$variables/BBHyperSnapshotBefore-$guid"
middle="$variables/BBHyperSnapshotMiddle-$guid"
after="$variables/BBHyperSnapshotAfter-$guid"
index=0x1500010
case "$1" in
    initialize)
        printf '\007\000\000\000original' > "$before"
        /usr/bin/tpm2 nvdefine "$index" -C o -s 8 -a 'ownerread|ownerwrite'
        printf 'original' | /usr/bin/tpm2 nvwrite "$index" -C o -i -
        ;;
    middle)
        printf '\007\000\000\000middle__' > "$middle"
        printf 'middle__' | /usr/bin/tpm2 nvwrite "$index" -C o -i -
        printf 'middle snapshot\n' > /bbh-data/proof
        /bin/busybox sync
        ;;
    change)
        printf '\007\000\000\000modified' > "$after"
        printf 'modified' | /usr/bin/tpm2 nvwrite "$index" -C o -i -
        printf 'after snapshot\n' > /bbh-data/proof
        /bin/busybox sync
        ;;
    verify)
        test "$(/bin/busybox tail -c +5 "$before")" = original
        test ! -e "$after"
        /usr/bin/tpm2 nvread "$index" -C o -s 8 -o /run/snapshot-nv
        test "$(/bin/busybox cat /run/snapshot-nv)" = original
        ;;
    verify-middle)
        test "$(/bin/busybox tail -c +5 "$before")" = original
        test "$(/bin/busybox tail -c +5 "$middle")" = middle__
        test ! -e "$after"
        /usr/bin/tpm2 nvread "$index" -C o -s 8 -o /run/snapshot-nv
        test "$(/bin/busybox cat /run/snapshot-nv)" = middle__
        ;;
    *) exit 2 ;;
esac
EOF
    chmod +x "$root/bin/test-snapshot-firmware"
fi

{
    for module in "${modules[@]}"; do
        modprobe --set-version "$release" --show-depends "$module"
    done
} | awk '$1 == "insmod" && !seen[$2]++ {print $2}' > "$work/modules"
touch "$root/etc/load-devices"
while read -r source; do
    module=$(basename "$source")
    case "$module" in
        # The default TCG CPU uses the generic CRC32C driver.
        crc32c-intel.ko|crc32c-intel.ko.*) continue ;;
        *.zst) module=${module%.zst}; zstd -qdc "$source" > "$root/lib/modules/$module" ;;
        *.xz)  module=${module%.xz}; xz -dc "$source" > "$root/lib/modules/$module" ;;
        *.gz)  module=${module%.gz}; gzip -dc "$source" > "$root/lib/modules/$module" ;;
        *)     cp "$source" "$root/lib/modules/$module" ;;
    esac
    printf '/bin/busybox insmod /lib/modules/%s\n' "$module" >> "$root/etc/load-devices"
done < "$work/modules"

cat > "$root/init" <<'EOF'
#!/bin/sh
set -eu
/bin/busybox mount -t proc proc /proc
/bin/busybox mount -t sysfs sys /sys
/bin/busybox mount -t devtmpfs dev /dev
exec > /dev/ttyS0 2>&1
. /etc/load-devices
if [ ! -d /sys/class/net/eth0 ]; then
    echo BBHYPER_OFFLINE_GUEST_CONSOLE_OK
fi
if [ -f /etc/mount-test-filesystem ]; then
    . /etc/mount-test-filesystem
fi
if [ -d /sys/class/net/eth0 ]; then
    /bin/busybox ip link set eth0 up
    /bin/busybox ip addr add 192.0.2.15/24 dev eth0
    /bin/busybox ip -6 addr add 2001:db8::15/64 dev eth0
    /bin/busybox ip route add default via 192.0.2.2
fi
for port in /sys/class/virtio-ports/*; do
    if [ "$(/bin/busybox cat "$port/name")" = org.qemu.guest_agent.0 ]; then
        exec /usr/sbin/qemu-ga -m virtio-serial -p "/dev/${port##*/}" -t /run
    fi
done
exit 1
EOF
cat > "$root/sbin/poweroff" <<'EOF'
#!/bin/sh
exec /bin/busybox poweroff -f
EOF
ln -s poweroff "$root/sbin/shutdown"
cat > "$root/bin/check-app" <<'EOF'
#!/bin/sh
set -eu
[ "$1" != fail ] || exit 7
/bin/busybox ip addr show dev eth0 | /bin/busybox grep -q '192.0.2.15/24'
[ "$(/bin/busybox cat /sys/class/net/eth0/address)" != "$2" ]
if /bin/busybox wget -T 2 -O /dev/null "http://192.0.2.2:$1/"; then
    exit 8
fi
EOF
chmod +x "$root/init" "$root/bin/check-app" "$root/sbin/poweroff"
(cd "$root" && find . -print0 | cpio --null -o -H newc --quiet | gzip -1) > "$boot/guest.img"
install -m 0644 "$kernel" "$boot/vmlinuz"
cat > "$boot/grub/grub.cfg" <<'EOF'
set timeout=0
set default=0
menuentry "BBHyper restore check fixture" {
    linux /boot/vmlinuz rdinit=/init console=ttyS0,115200n8 loglevel=4 panic=-1
    initrd /boot/guest.img
}
EOF
grub-mkrescue "${grub_options[@]}" --output="$output" "$work/media"

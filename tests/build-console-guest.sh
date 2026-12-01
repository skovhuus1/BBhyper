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
    input_modules+=(button)
    printf 'Preparing graphical guest with appliance kernel %s.\n' "$release"
fi

root="$temp/initramfs"
boot="$temp/iso/boot"
mkdir -p "$root"/{bin,dev,etc,lib/modules,proc,sys} "$boot/grub"
mknod -m 0600 "$root/dev/console" c 5 1
mknod -m 0666 "$root/dev/null" c 1 3
install -m 0755 /usr/bin/busybox "$root/bin/busybox"
cc -O2 -Wall -Wextra -Werror -static -o "$root/bin/check-input" "$tests/fixtures/guest-console.c"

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
. /etc/load-input
if [ -c /dev/tty0 ]; then
    printf '\nBBHyper graphical console test guest\n' > /dev/tty0
fi
exec /bin/check-input
EOF
chmod +x "$root/init"
(cd "$root" && find . -print0 | cpio --null -o -H newc --quiet | gzip -1) > "$boot/guest.img"
install -m 0644 "$kernel" "$boot/vmlinuz"
cat > "$boot/grub/grub.cfg" <<'EOF'
set timeout=0
set default=0
menuentry "BBHyper guest console probe" {
    linux /boot/vmlinuz rdinit=/init console=tty0 console=ttyS0,115200n8 loglevel=4 panic=-1
    initrd /boot/guest.img
}
EOF
grub-mkrescue --directory=/usr/lib/grub/i386-pc --output="$output" "$temp/iso"

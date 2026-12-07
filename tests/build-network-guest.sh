#!/usr/bin/env bash
set -euo pipefail

output=$1
address=$2
peer=${3:-}
isolated_peer=${4:-}
secondary_address=${BBHYPER_TEST_SECONDARY_ADDRESS:-}
secondary_peer=${BBHYPER_TEST_SECONDARY_PEER:-}
hotplug=${BBHYPER_TEST_HOTPLUG:-0}
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT

root="$scratch/initramfs"
boot="$scratch/iso/boot"
mkdir -p "$root"/{bin,dev,etc,lib/modules,proc,sys} "$boot/grub"
install -m 0755 /usr/bin/busybox "$root/bin/busybox"
for app in insmod ip mount ping sleep; do
    ln -s busybox "$root/bin/$app"
done

{
    modprobe --show-depends virtio_pci
    modprobe --show-depends virtio_net
    if [[ ${BBHYPER_TEST_NIC_MODELS:-0} == 1 ]]; then
        for driver in e1000 e1000e 8139cp; do
            modprobe --show-depends "$driver"
        done
    fi
} | awk '$1 == "insmod" && !seen[$2]++ {print $2}' > "$scratch/guest-modules"
while IFS= read -r source; do
    module=$(basename "$source")
    case "$module" in
        *.zst) module=${module%.zst}; zstd -qdc "$source" > "$root/lib/modules/$module" ;;
        *.xz)  module=${module%.xz}; xz -dc "$source" > "$root/lib/modules/$module" ;;
        *.gz)  module=${module%.gz}; gzip -dc "$source" > "$root/lib/modules/$module" ;;
        *)     cp "$source" "$root/lib/modules/$module" ;;
    esac
    printf 'insmod /lib/modules/%s\n' "$module" >> "$root/etc/load-virtio"
done < "$scratch/guest-modules"
touch "$root/etc/load-virtio"

cat > "$root/init" <<EOF
#!/bin/busybox sh
export PATH=/bin
address='$address'
peer='$peer'
isolated_peer='$isolated_peer'
secondary_address='$secondary_address'
secondary_peer='$secondary_peer'
hotplug='$hotplug'
EOF
cat >> "$root/init" <<'EOF'
set -eu
mount -t proc proc /proc
mount -t sysfs sys /sys
mount -t devtmpfs dev /dev
. /etc/load-virtio
ip address add "$address/24" dev eth0
ip link set eth0 up

if [ -n "$secondary_address" ]; then
    if [ "$hotplug" = 1 ]; then
        while [ ! -e /sys/class/net/eth1 ]; do
            if ping -I eth0 -n -c 1 -W 2 "$peer"; then printf 'BBHYPER_HOTPLUG_WAITING\n'; fi
            sleep 1
        done
    fi
    ip address add "$secondary_address/24" dev eth1
    ip link set eth1 up
    for attempt in 1 2 3 4 5; do
        if ping -I eth0 -n -c 1 -W 2 "$peer" && ping -I eth1 -n -c 1 -W 2 "$secondary_peer"; then
            result=BBHYPER_TWO_VIFS_READY
            break
        fi
    done
    result=${result:-BBHYPER_TWO_VIFS_NO_PEER}
elif [ -n "$peer" ] && [ -n "$isolated_peer" ]; then
    for attempt in 1 2 3 4 5; do
        if ping -n -c 1 -W 2 -s 1472 "$peer"; then
            if ping -n -c 2 -W 2 "$isolated_peer"; then
                result=BBHYPER_VLAN_LEAK
            else
                result=BBHYPER_VLAN_ISOLATED
            fi
            break
        fi
    done
    result=${result:-BBHYPER_VLAN_NO_PEER}
else
    result=BBHYPER_VLAN_READY
fi

while true; do
    printf '%s\n' "$result"
    sleep 1
done
EOF
chmod +x "$root/init"
(cd "$root" && find . -print0 | cpio --null -o -H newc --quiet | gzip -1) > "$boot/guest.img"
sudo install -m 0644 "/boot/vmlinuz-$(uname -r)" "$boot/vmlinuz"
cat > "$boot/grub/grub.cfg" <<'EOF'
set timeout=0
set default=0
menuentry "BBHyper guest network probe" {
    linux /boot/vmlinuz rdinit=/init console=ttyS0 net.ifnames=0 panic=-1
    initrd /boot/guest.img
}
EOF
grub-mkrescue --directory=/usr/lib/grub/i386-pc --output="$output" "$scratch/iso"

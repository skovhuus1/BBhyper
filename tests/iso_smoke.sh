#!/bin/bash
set -euo pipefail

image=$(realpath -- "$1")
test -s "$image"
work=$(mktemp -d)
pid=
cleanup() {
    if [[ -n $pid ]]; then
        kill "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
    fi
}
trap cleanup EXIT

iso_entry() {
    xorriso -indev "$image" -find /live -type f -name "$1" -exec echo 2>/dev/null |
        sed -n "s|^'\(/live/[^']*\)'$|\1|p"
}
kernel=$(iso_entry 'vmlinuz*')
initrd=$(iso_entry 'initrd*')
[[ $kernel == /live/* && $initrd == /live/* && $kernel != *$'\n'* && $initrd != *$'\n'* ]]
xorriso -osirrox on -indev "$image" -extract "$kernel" "$work/vmlinuz" -extract "$initrd" "$work/initrd"

acceleration=tcg
if [[ -r /dev/kvm && -w /dev/kvm ]]; then
    acceleration=kvm
fi
qemu-system-x86_64 -machine q35 -accel "$acceleration" -m 1792 -smp 2 \
    -nic none -display none -monitor none -serial "file:$work/serial.txt" -no-reboot \
    -cdrom "$image" -kernel "$work/vmlinuz" -initrd "$work/initrd" \
    -append 'boot=live console=ttyS0,115200' &
pid=$!
for ((waited=0; waited<240; waited+=2)); do
    if grep -Fq 'BBHyper 0.1.0 Console' "$work/serial.txt" 2>/dev/null; then
        echo "BBHyper ISO reached its local console without a network using $acceleration."
        exit 0
    fi
    if ! kill -0 "$pid" 2>/dev/null; then
        break
    fi
    sleep 2
done
tail -80 "$work/serial.txt" >&2
exit 1

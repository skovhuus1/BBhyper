#!/bin/bash
set -euo pipefail
umask 077

tests=$(cd -- "$(dirname -- "$0")" && pwd -P)
if [[ $# == 0 ]]; then
    test "$EUID" = 0
    work=$(mktemp -d /var/tmp/bbh-rolling-guest.XXXXXXXX)
    trap 'rm -rf -- "$work"' EXIT
    ssh-keygen -q -t ed25519 -N '' -f "$work/client"
    vm=$(< /proc/sys/kernel/random/uuid)
    python3 -B "$tests/build-rolling-guest.py" "$work/disk" "$vm" "$work/client.pub"
    unshare --net -- bash "$0" --isolated "$work" "$vm" "$(readlink /proc/self/ns/net)"
    exit
fi

test "$#" = 4
test "$1" = --isolated
test "$EUID" = 0
test "$(readlink /proc/self/ns/net)" != "$4"
work=$2 vm=$3
test -c /dev/kvm
ip link set lo up
for subnet in 35 36; do
    tap=bbhguest$subnet
    ip tuntap add dev "$tap" mode tap
    ip addr add "10.77.$subnet.1/29" dev "$tap"
    ip link set "$tap" up
done
cat > "$work/ssh-config" <<CONFIG
Host 10.77.35.2 10.77.36.2
    User bbh-guest
    IdentityFile $work/client
    UserKnownHostsFile $work/disk/known_hosts
    GlobalKnownHostsFile /dev/null
    StrictHostKeyChecking yes
    IdentitiesOnly yes
    BatchMode yes
    ConnectTimeout 2
CONFIG
qemu-system-x86_64 -machine q35 -accel kvm -cpu host -smp 1 -m 768 -uuid "$vm" -display none -monitor none -nic none \
    -drive "file=$work/disk/guest.qcow2,if=none,format=qcow2,id=systemdisk" \
    -device virtio-blk-pci,drive=systemdisk,bootindex=1 \
    -device virtio-serial-pci -chardev "socket,path=$work/guest-agent.sock,server=on,wait=off,id=ga" \
    -device virtserialport,chardev=ga,name=org.qemu.guest_agent.0 \
    -netdev tap,id=guest,ifname=bbhguest35,script=no,downscript=no \
    -device "virtio-net-pci,netdev=guest,mac=$(< "$work/disk/mac")" \
    -netdev tap,id=secondary,ifname=bbhguest36,script=no,downscript=no \
    -device "virtio-net-pci,netdev=secondary,mac=$(< "$work/disk/secondary-mac")" \
    -serial "file:$work/guest.log" &
pid=$!
cleanup() {
    local result=$?
    if ((result != 0)); then
        ip neigh show >&2 || true
        tail -8 "$work"/ssh-*.log >&2 || true
        tail -60 "$work/guest.log" >&2
    fi
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
}
trap cleanup EXIT

verify_guest_interface() {
    local address=$1 mac=$2 attempt
    for ((attempt=0; attempt<40; attempt++)); do
        if ssh -F "$work/ssh-config" "$address" 'sudo -n systemctl is-active --quiet qemu-guest-agent.service' \
            >/dev/null 2>"$work/ssh-$address.log"; then break; fi
        kill -0 "$pid"
        sleep 1
    done
    test "$attempt" -lt 40
    ssh -F "$work/ssh-config" "$address" sh -s -- "$address/29" "$mac" <<'GUEST'
set -eu
device=$(ip -o -4 addr show scope global | awk -v address="$1" '$4 == address {print $2}')
test "$(cat "/sys/class/net/$device/address")" = "$2"
test "$(findmnt -no FSTYPE -T /var/tmp)" = ext4
GUEST
}
verify_guest_interface 10.77.35.2 "$(< "$work/disk/mac")"
verify_guest_interface 10.77.36.2 "$(< "$work/disk/secondary-mac")"

python3 -B - "$tests/live-migration-acceptance.py" "$work/ssh-config" "$vm" <<'PYTHON'
from pathlib import Path
import runpy
import sys
from uuid import uuid4

GuestWitness = runpy.run_path(sys.argv[1])["GuestWitness"]
config, vm = Path(sys.argv[2]), sys.argv[3]
with (
    GuestWitness("10.77.35.2", vm, str(uuid4()), 12, config) as primary,
    GuestWitness("10.77.36.2", vm, str(uuid4()), 12, config) as secondary,
):
    for witness in (primary, secondary):
        witness.wait_next()
        if witness.sequence < 2:
            raise RuntimeError("The guest did not acknowledge two durable writes on each interface")
    if primary.boot != secondary.boot:
        raise RuntimeError("The two interfaces did not answer from the same guest boot")
print("BBHYPER_ROLLING_GUEST_WRITES_OK")
print("BBHYPER_ROLLING_GUEST_TWO_INTERFACES_OK")
PYTHON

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
ip tuntap add dev bbhguest mode tap
ip addr add 10.77.35.1/29 dev bbhguest
ip link set bbhguest up
cat > "$work/ssh-config" <<CONFIG
Host 10.77.35.2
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
    -netdev tap,id=guest,ifname=bbhguest,script=no,downscript=no \
    -device "virtio-net-pci,netdev=guest,mac=$(< "$work/disk/mac")" -serial "file:$work/guest.log" &
pid=$!
cleanup() {
    local result=$?
    if ((result != 0)); then
        ip neigh show dev bbhguest >&2 || true
        tail -8 "$work/ssh-status.log" >&2 || true
        tail -60 "$work/guest.log" >&2
    fi
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
}
trap cleanup EXIT

for ((attempt=0; attempt<40; attempt++)); do
    if ssh -F "$work/ssh-config" 10.77.35.2 'sudo -n systemctl is-active --quiet qemu-guest-agent.service' \
        >/dev/null 2>"$work/ssh-status.log"; then break; fi
    kill -0 "$pid"
    sleep 1
done
test "$attempt" -lt 40
ssh -F "$work/ssh-config" 10.77.35.2 'test "$(findmnt -no FSTYPE -T /var/tmp)" = ext4'
python3 -B - "$tests/live-migration-acceptance.py" "$work/ssh-config" "$vm" <<'PYTHON'
from pathlib import Path
import runpy
import sys
from uuid import uuid4

GuestWitness = runpy.run_path(sys.argv[1])["GuestWitness"]
with GuestWitness("10.77.35.2", sys.argv[3], str(uuid4()), 12, Path(sys.argv[2])) as witness:
    witness.wait_next()
    if witness.sequence < 2:
        raise RuntimeError("The booted guest did not acknowledge two durable writes")
print("BBHYPER_ROLLING_GUEST_WRITES_OK")
PYTHON

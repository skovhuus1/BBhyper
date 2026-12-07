#!/bin/bash
set -euo pipefail
umask 077

tests=$(cd -- "$(dirname -- "$0")" && pwd -P)
if [[ ${1:-} != --inside ]]; then
    if [[ $# == 0 || ${1:-} == --help ]]; then
        printf 'Usage: sudo bash %s BBHyper-amd64.iso [--guest] [-- command [arg ...]]\n' "$0"
        exit "$(( $# == 0 ))"
    fi
    test "$EUID" = 0
    image=$(realpath -- "$1")
    shift
    test -s "$image"
    unset BBHYPER_LAB_GUEST_DIR BBHYPER_LAB_GUEST_ID
    with_guest=no
    if [[ ${1:-} == --guest ]]; then with_guest=yes; shift; fi
    if [[ $# != 0 ]]; then test "$1" = --; shift; test $# -gt 0; fi
    if [[ $with_guest == yes ]]; then
        BBHYPER_LAB_GUEST_DIR=$(mktemp -d /var/tmp/bbh-rolling-disk.XXXXXXXX)
        trap 'rm -rf -- "$BBHYPER_LAB_GUEST_DIR"' EXIT
        BBHYPER_LAB_GUEST_ID=$(< /proc/sys/kernel/random/uuid)
        export BBHYPER_LAB_GUEST_DIR BBHYPER_LAB_GUEST_ID
        ssh-keygen -q -t ed25519 -N '' -f "$BBHYPER_LAB_GUEST_DIR/client"
        python3 -B "$tests/build-rolling-guest.py" "$BBHYPER_LAB_GUEST_DIR/disk" "$BBHYPER_LAB_GUEST_ID" "$BBHYPER_LAB_GUEST_DIR/client.pub"
        unshare --net --mount --propagation private -- bash "$tests/rolling-update-lab.sh" \
            --inside "$(readlink /proc/self/ns/net)" "$image" "$@"
        exit
    fi
    exec unshare --net --mount --propagation private -- bash "$tests/rolling-update-lab.sh" \
        --inside "$(readlink /proc/self/ns/net)" "$image" "$@"
fi
test "$EUID" = 0
test "$(readlink /proc/self/ns/net)" != "$2"
image=$3
shift 3
test -c /dev/kvm
command -v etcdctl >/dev/null
source "$tests/boot-media.sh"
subnet=10.77.34
work=$(mktemp -d /var/tmp/bbh-rolling.XXXXXXXX)
pids=()
cleanup() {
    local result=$?
    if ((result != 0)); then
        for log in "$work"/*/*.log; do
            if [[ -f $log ]]; then printf '\n%s\n' "$log"; tail -65 "$log"; fi
        done
    fi
    for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; done
    for pid in "${pids[@]}"; do wait "$pid" 2>/dev/null || true; done
    close_media "$work"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

mount_media "$image" "$work/media"
kernel=$(boot_file "$work/media/install/vmlinuz")
initrd=$(boot_file "$work/media/install/initrd.gz")
ip link set lo up
ip link add bbh-lab type bridge
ip address add "$subnet.1/29" dev bbh-lab
ip link set bbh-lab up
if [[ -n ${BBHYPER_LAB_GUEST_DIR:-} ]]; then
    ip link add bbh-guest type bridge
    ip link set bbh-guest up
    ip link add link bbh-guest name bbh-guest.204 type vlan id 204
    ip addr add 10.77.35.1/29 dev bbh-guest.204
    ip link set bbh-guest.204 up
    ip link add link bbh-guest name bbh-guest.205 type vlan id 205
    ip addr add 10.77.36.1/29 dev bbh-guest.205
    ip link set bbh-guest.205 up
fi

ssh-keygen -q -t ed25519 -N '' -f "$work/client"
openssl rand -hex 18 > "$work/password"
cat > "$work/ssh-config" <<CONFIG
Host $subnet.2 $subnet.3 $subnet.4
    User bbhyper-ci
    IdentityFile $work/client
    UserKnownHostsFile $work/known-hosts
    GlobalKnownHostsFile /dev/null
    StrictHostKeyChecking yes
    IdentitiesOnly yes
    BatchMode yes
    ConnectTimeout 4
CONFIG
if [[ -n ${BBHYPER_LAB_GUEST_DIR:-} ]]; then
    cat >> "$work/ssh-config" <<GUEST
Host 10.77.35.2 10.77.36.2
    User bbh-guest
    IdentityFile $BBHYPER_LAB_GUEST_DIR/client
    UserKnownHostsFile $BBHYPER_LAB_GUEST_DIR/disk/known_hosts
    GlobalKnownHostsFile /dev/null
    StrictHostKeyChecking yes
    IdentitiesOnly yes
    BatchMode yes
    ConnectTimeout 2
GUEST
fi

install_vm() {
    local node=$1 role=$2 dir=$work/$1 address=$subnet.$1 mac=52:54:00:bb:34:0$1
    local install_disk=/dev/disk/by-id/virtio-bbh-ci-install boot_disk=/dev/vda
    if [[ $role == compute ]]; then install_disk=/dev/sda; boot_disk=/dev/sda; fi
    mkdir "$dir"
    qemu-img create -q -f qcow2 "$dir/system.qcow2" 14G
    cat /proc/sys/kernel/random/uuid > "$dir/system-uuid"
    ssh-keygen -q -t ed25519 -N '' -f "$dir/bbh-lab-host-key"
    printf '%s %s\n' "$address" "$(cut -d' ' -f1,2 "$dir/bbh-lab-host-key.pub")" >> "$work/known-hosts"
    cp -- "$work/client.pub" "$dir/bbh-lab-client.pub"
    cp -- "$work/password" "$dir/bbh-lab-password"
    cp -- "$tests/fixtures/rolling-update-lab-late.sh" "$dir/bbh-ci-install-check"
    sed -e "s|^d-i netcfg/get_hostname string .*|d-i netcfg/get_hostname string bbh-lab-$node|" \
        -e "s|^d-i partman-auto/disk string .*|d-i partman-auto/disk string $install_disk|" \
        -e "s|^d-i grub-installer/bootdev string .*|d-i grub-installer/bootdev string $boot_disk|" \
        "$tests/installer-preseed.cfg" > "$dir/preseed.cfg"
    printf '%s\n' "$role" > "$dir/bbh-lab-role"
    printf '%s\n' "$address" > "$dir/bbh-lab-address"
    printf '%s\n' "$mac" > "$dir/bbh-lab-mac"
    cp -- "$initrd" "$dir/initrd"
    (cd -- "$dir" && printf '%s\n' preseed.cfg bbh-ci-install-check bbh-lab-role bbh-lab-address bbh-lab-mac \
        bbh-lab-host-key bbh-lab-host-key.pub bbh-lab-client.pub bbh-lab-password | cpio --quiet -o -H newc | gzip -n) >> "$dir/initrd"
}

vm_args() {
    local node=$1 dir=$work/$1
    vm=(-machine q35 -accel kvm -cpu host -smp 2 -m 2304 -nic none -display none -monitor none \
        -uuid "$(< "$dir/system-uuid")" \
        -drive "file=$dir/system.qcow2,if=none,format=qcow2,id=systemdisk")
    if [[ $node == 2 ]]; then
        vm+=(-device virtio-blk-pci,drive=systemdisk,serial=bbh-ci-install,bootindex=1)
    else
        # QEMU's ATA disks answer SMART queries from the appliance's real disk probe.
        vm+=(-device ide-hd,bus=ide.0,drive=systemdisk,serial=bbh-lab-system,bootindex=1)
    fi
}

install_vm 2 all-in-one
install_vm 3 compute
install_vm 4 compute
for node in 2 3 4; do
    vm_args "$node"
    kernel_args='auto=true priority=critical console=ttyS0,115200'
    if [[ $node != 2 ]]; then kernel_args+=' bbhyper.role=compute'; fi
    printf 'Starting installer for lab node %s\n' "$node"
    timeout --foreground 780 qemu-system-x86_64 "${vm[@]}" -no-reboot -serial "file:$work/$node/install.log" -cdrom "$image" \
        -kernel "$kernel" -initrd "$work/$node/initrd" -append "$kernel_args" &
    pids+=("$!")
done
for node in 2 3 4; do
    result=0
    wait "${pids[node - 2]}" || result=$?
    if ((result != 0)); then
        printf 'Installer for lab node %s exited with status %s\n' "$node" "$result" >&2
        exit "$result"
    fi
    printf 'Installer finished for lab node %s\n' "$node"
done
pids=()

for node in 2 3 4; do
    tap=bbh-lab$node
    ip tuntap add dev "$tap" mode tap
    ip link set "$tap" master bbh-lab up
    vm_args "$node"
    if [[ $node != 2 ]]; then
        port=1
        for disk in a b; do
            qemu-img create -q -f qcow2 "$work/$node/pool-$disk.qcow2" 8G
            vm+=(-drive "file=$work/$node/pool-$disk.qcow2,if=none,format=qcow2,id=pool$disk" \
                -device "ide-hd,bus=ide.$port,drive=pool$disk,serial=bbh-lab-pool-$disk")
            port=$((port + 1))
        done
        if [[ -n ${BBHYPER_LAB_GUEST_DIR:-} ]]; then
            guest_tap=bbh-guest$node
            ip tuntap add dev "$guest_tap" mode tap
            ip link set "$guest_tap" master bbh-guest up
            vm+=(-netdev "tap,id=guest,ifname=$guest_tap,script=no,downscript=no" \
                -device "virtio-net-pci,netdev=guest,mac=52:54:00:bb:35:0$node")
        fi
    fi
    qemu-system-x86_64 "${vm[@]}" -boot c -netdev "tap,id=lab,ifname=$tap,script=no,downscript=no" \
        -device "virtio-net-pci,netdev=lab,mac=52:54:00:bb:34:0$node" -serial "file:$work/$node/host.log" &
    pids+=("$!")
done

for node in 2 3 4; do
    deadline=$((SECONDS + 125))
    for (( ; SECONDS < deadline; )); do
        # The minimal appliance exposes systemd's local control socket to root.
        if ssh -F "$work/ssh-config" "$subnet.$node" \
            'sudo -n systemctl is-active --quiet bbh-agent.service && cat /proc/sys/kernel/random/boot_id' \
            > "$work/$node/readiness.log" 2>&1; then
            tail -1 "$work/$node/readiness.log" > "$work/$node/boot-id"
            break
        fi
        if grep -Fq 'Host key verification failed' "$work/$node/readiness.log"; then break; fi
        sleep 1
    done
    if [[ ! -s $work/$node/boot-id ]]; then
        printf 'Lab node %s did not confirm SSH and agent readiness at %s\n' "$node" "$subnet.$node" >&2
        ip -br -4 addr show >&2
        ip neigh show dev bbh-lab >&2
        exit 1
    fi
    printf 'BBHYPER_ROLLING_LAB_HOST_READY %s\n' "$node"
done
test "$(sort -u "$work"/*/boot-id | wc -l)" = 3

for node in 3 4; do
    ssh -F "$work/ssh-config" "$subnet.$node" 'sudo -n bash -s' <<'HOST'
set -euo pipefail
test -e /etc/bbhyper/compute-only
test -c /dev/kvm
udevadm settle --timeout=10
first=/dev/disk/by-id/ata-QEMU_HARDDISK_bbh-lab-pool-a
second=/dev/disk/by-id/ata-QEMU_HARDDISK_bbh-lab-pool-b
test -b "$first"
test -b "$second"
test "$(lsblk -dn -o SERIAL "$first")" = bbh-lab-pool-a
test "$(lsblk -dn -o SERIAL "$second")" = bbh-lab-pool-b
# Linux may enumerate the same ATA disks in a different order after reboot.
zpool create -o cachefile=/etc/zfs/zpool.cache -o ashift=12 -O mountpoint=none -O compression=lz4 bbhroll mirror "$first" "$second"
status=$(zpool status -P bbhroll)
grep -Eq 'mirror-0[[:space:]]+ONLINE' <<< "$status"
grep -Fq "$first" <<< "$status"
grep -Fq "$second" <<< "$status"
HOST
    ssh -F "$work/ssh-config" "$subnet.$node" 'sudo -n zpool list -Hp -o guid bbhroll' > "$work/$node/pool-guid"
done
test "$(sort -u "$work"/*/pool-guid | wc -l)" = 2
printf '%s\n' BBHYPER_ROLLING_LAB_MIRRORS_READY

export BBHYPER_LAB_ORIGIN="https://$subnet.2" BBHYPER_LAB_CA="$work/management-ca.pem" BBHYPER_LAB_USER=bbhyper-ci
export BBHYPER_LAB_PASSWORD_FILE="$work/password" BBHYPER_LAB_SSH_CONFIG="$work/ssh-config"
export BBHYPER_LAB_FIRST="$subnet.3" BBHYPER_LAB_LAST="$subnet.4"
BBHYPER_LAB_FIRST_POOL=$(< "$work/3/pool-guid")
BBHYPER_LAB_LAST_POOL=$(< "$work/4/pool-guid")
export BBHYPER_LAB_FIRST_POOL BBHYPER_LAB_LAST_POOL
ssh -F "$work/ssh-config" "$subnet.2" 'sudo -n cat /var/lib/bbhyper/credentials/tls.crt' > "$BBHYPER_LAB_CA"
curl --silent --show-error --fail --noproxy '*' --cacert "$BBHYPER_LAB_CA" \
    --max-time 4 --retry 20 --retry-connrefused --retry-delay 2 "$BBHYPER_LAB_ORIGIN/health/ready" >/dev/null
registration=$(python3 -B "$tests/fixtures/rolling-update-lab-enroll.py")
read -r BBHYPER_LAB_CLUSTER_ID BBHYPER_LAB_FIRST_HOST BBHYPER_LAB_LAST_HOST <<< "$registration"
export BBHYPER_LAB_CLUSTER_ID BBHYPER_LAB_FIRST_HOST BBHYPER_LAB_LAST_HOST
python3 -B "$tests/fixtures/rolling-update-lab-quorum.py"
if [[ -n ${BBHYPER_LAB_GUEST_DIR:-} ]]; then
    export BBHYPER_LAB_GUEST_SSH=10.77.35.2
    python3 -B "$tests/fixtures/rolling-update-lab-guest.py" "$BBHYPER_LAB_GUEST_DIR/disk/guest.qcow2"
    # The rollout requires a successful restore check for the active guest.
    # Publish that proof before asking management for an eligible plan.
    python3 -B "$tests/fixtures/rolling-update-lab-backup.py"
fi

printf '%s\n' BBHYPER_ROLLING_LAB_READY
if [[ $# != 0 ]]; then "$@"; fi

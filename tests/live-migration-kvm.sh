#!/usr/bin/env bash
set -euo pipefail
umask 077
if [[ $# != 2 || ! -r $1 || ! -x $2 || ! -c /dev/kvm || $EUID != 0 ]]; then
    printf 'Run as root with /dev/kvm, a guest ISO from build-console-guest.sh and the compute-engine test binary.\n' >&2
    exit 2
fi
fixture=$(realpath -- "$1")
export BBHYPER_TEST_MIGRATION_MONITOR
BBHYPER_TEST_MIGRATION_MONITOR=$(realpath -- "$2")
tests=$(cd -- "$(dirname -- "$0")" && pwd -P)
scratch=$(mktemp -d "${TMPDIR:-/tmp}/bbh-migration.XXXXXXXX")
source_created=false
target_created=false
peer_source_created=false
peer_target_created=false
cleanup() {
    if $peer_source_created; then
        ip netns del "$BBH_MIG_PEER_SOURCE_NAMESPACE" 2>/dev/null || true
    fi
    if $peer_target_created; then
        ip netns del "$BBH_MIG_PEER_TARGET_NAMESPACE" 2>/dev/null || true
    fi
    if $source_created; then
        ip netns del "$BBH_MIG_SOURCE_NAMESPACE" 2>/dev/null || true
    fi
    if $target_created; then
        ip netns del "$BBH_MIG_TARGET_NAMESPACE" 2>/dev/null || true
    fi
    rm -rf -- "$scratch"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
cd -- "$scratch"
xorriso -osirrox on -indev "$fixture" -extract /boot/vmlinuz vmlinuz -extract /boot/guest.img guest.img >/dev/null 2>&1
mkdir root cancel commit discard wrong-name wrong-ca
(cd root; gzip -dc ../guest.img | cpio -id --quiet --no-absolute-filenames)
gcc -Wall -Wextra -Werror -O2 -static -o root/bin/write-workload "$tests/fixtures/guest-migration-io.c"
cat > root/init <<'INIT'
#!/bin/busybox sh
set -eu
/bin/busybox mount -t devtmpfs dev /dev
exec > /dev/ttyS0 2>&1
/bin/busybox insmod /lib/modules/virtio_blk.ko
exec /bin/write-workload
INIT
chmod 755 root/init
(cd root; find . -print0 | cpio --null -o -H newc --quiet | gzip -1) > workload.img
suffix=${PWD##*.}
export BBH_MIG_SOURCE_NAMESPACE="bbhm-${suffix}-source"
export BBH_MIG_TARGET_NAMESPACE="bbhm-${suffix}-target"
export BBH_MIG_PEER_SOURCE_NAMESPACE="bbhm-${suffix}-peer-source"
export BBH_MIG_PEER_TARGET_NAMESPACE="bbhm-${suffix}-peer-target"
ip netns add "$BBH_MIG_SOURCE_NAMESPACE"
source_created=true
ip netns add "$BBH_MIG_TARGET_NAMESPACE"
target_created=true
ip netns add "$BBH_MIG_PEER_SOURCE_NAMESPACE"
peer_source_created=true
ip netns add "$BBH_MIG_PEER_TARGET_NAMESPACE"
peer_target_created=true
ip -n "$BBH_MIG_PEER_SOURCE_NAMESPACE" link add bbh-data type veth peer name bbh-data netns "$BBH_MIG_PEER_TARGET_NAMESPACE"
ip -n "$BBH_MIG_PEER_SOURCE_NAMESPACE" address add 198.18.47.1/29 dev bbh-data
ip -n "$BBH_MIG_PEER_SOURCE_NAMESPACE" address add 198.18.47.3/32 dev bbh-data
ip -n "$BBH_MIG_PEER_SOURCE_NAMESPACE" -6 address add 2001:db8:47::1/64 dev bbh-data nodad
ip -n "$BBH_MIG_PEER_SOURCE_NAMESPACE" -6 address add 2001:db8:47::3/128 dev bbh-data nodad
ip -n "$BBH_MIG_PEER_SOURCE_NAMESPACE" link set bbh-data up
ip -n "$BBH_MIG_PEER_TARGET_NAMESPACE" address add 198.18.47.2/29 dev bbh-data
ip -n "$BBH_MIG_PEER_TARGET_NAMESPACE" -6 address add 2001:db8:47::2/64 dev bbh-data nodad
ip -n "$BBH_MIG_PEER_TARGET_NAMESPACE" link set bbh-data up
scenarios=(discard cancel commit wrong-name wrong-ca)
for scenario in "${scenarios[@]}"; do
    if ! python3 -I -u "$tests/live-migration-kvm.py" "$PWD/$scenario" "$scenario"; then
        for output in "$scenario"/*.log "$scenario"/*.serial; do
            if [ -f "$output" ]; then tail -n 10 -- "$output"; fi
        done
        exit 1
    fi
done

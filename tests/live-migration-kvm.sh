#!/usr/bin/env bash
set -euo pipefail
umask 077
if [[ $# != 1 || ! -r $1 || ! -c /dev/kvm || $EUID != 0 ]]; then
    printf 'Run as root with /dev/kvm and a guest ISO from build-console-guest.sh.\n' >&2
    exit 2
fi
fixture=$(realpath -- "$1")
tests=$(cd -- "$(dirname -- "$0")" && pwd -P)
scratch=$(mktemp -d "${TMPDIR:-/tmp}/bbh-migration.XXXXXXXX")
source_created=false
target_created=false
link_in_default_namespace=false
cleanup() {
    if $link_in_default_namespace; then
        ip link del "$source_link" 2>/dev/null || true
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
mkdir root cancel commit wrong-name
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
mkdir client server
openssl req -x509 -nodes -newkey rsa:2048 -sha256 -days 1 -subj '/CN=BBHyper disposable migration CA' \
    -keyout ca-key.pem -out ca-cert.pem >/dev/null 2>&1
for role in client server; do
    if [[ $role == server ]]; then
        name=bbh-migration-target
    else
        name=bbh-migration-source
    fi
    openssl req -new -nodes -newkey rsa:2048 -subj "/CN=$name" \
        -keyout "$role/$role-key.pem" -out "$role/request.csr" >/dev/null 2>&1
    printf 'subjectAltName=DNS:%s\nextendedKeyUsage=%sAuth\nkeyUsage=digitalSignature,keyEncipherment\n' \
        "$name" "$role" > "$role/extensions"
    openssl x509 -req -in "$role/request.csr" -CA ca-cert.pem -CAkey ca-key.pem -CAcreateserial \
        -days 1 -sha256 -extfile "$role/extensions" -out "$role/$role-cert.pem" >/dev/null 2>&1
    cp ca-cert.pem "$role/ca-cert.pem"
done

suffix=${PWD##*.}
export BBH_MIG_SOURCE_NAMESPACE="bbhm-${suffix}-source"
export BBH_MIG_TARGET_NAMESPACE="bbhm-${suffix}-target"
source_link="ms${suffix}"
target_link="mt${suffix}"
ip netns add "$BBH_MIG_SOURCE_NAMESPACE"
source_created=true
ip netns add "$BBH_MIG_TARGET_NAMESPACE"
target_created=true
ip link add "$source_link" type veth peer name "$target_link"
link_in_default_namespace=true
ip link set "$source_link" netns "$BBH_MIG_SOURCE_NAMESPACE"
link_in_default_namespace=false
ip link set "$target_link" netns "$BBH_MIG_TARGET_NAMESPACE"
ip -n "$BBH_MIG_SOURCE_NAMESPACE" address add 192.0.2.1/24 dev "$source_link"
ip -n "$BBH_MIG_TARGET_NAMESPACE" address add 192.0.2.2/24 dev "$target_link"
ip -n "$BBH_MIG_SOURCE_NAMESPACE" link set "$source_link" up
ip -n "$BBH_MIG_TARGET_NAMESPACE" link set "$target_link" up
scenarios=(wrong-name cancel commit)
for scenario in "${scenarios[@]}"; do
    if ! python3 -I -u "$tests/live-migration-kvm.py" "$PWD/$scenario" "$scenario"; then
        for output in "$scenario"/*.log "$scenario"/*.serial; do
            if [ -f "$output" ]; then tail -n 10 -- "$output"; fi
        done
        exit 1
    fi
done

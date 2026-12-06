#!/usr/bin/env bash
set -euo pipefail

stage=$(mktemp -d /var/tmp/bbh-kernel-namespace.XXXXXXXX)
trap 'rm -rf -- "$stage"' EXIT
initramfs="$stage/initrd.img-lab"
kernel="$stage/vmlinuz-lab"
printf 'initramfs\n' > "$initramfs"
printf 'kernel\n' > "$kernel"

observed=$(systemd-run --quiet --wait --collect --pipe \
    --property=ProtectSystem=strict --property="InaccessiblePaths=$initramfs" \
    /bin/sh -eu -c 'test -s "$2"; test ! -s "$1"; printf "bootfile isolated\n"' sh "$initramfs" "$kernel")
test "$observed" = 'bootfile isolated'
test "$(cat "$initramfs")" = initramfs
test "$(cat "$kernel")" = kernel
printf 'BBHYPER_KERNEL_NAMESPACE_OK\n'

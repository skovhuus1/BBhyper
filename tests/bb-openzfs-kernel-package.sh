#!/usr/bin/env bash
set -euo pipefail

commit=777ba26e06120e3bcd75ab263da5dcfe3b20078b
stage=$(mktemp -d /var/tmp/bbh-openzfs-packages.XXXXXXXX)
trap 'rm -rf -- "$stage"' EXIT

git init --quiet "$stage/source"
git -C "$stage/source" fetch --quiet --depth=1 --no-tags https://github.com/skovhuus1/BBhyper.git "$commit"
test "$(git -C "$stage/source" rev-parse FETCH_HEAD)" = "$commit"
git -C "$stage/source" show FETCH_HEAD:host-os/prepare.hook.chroot |
    sed -n '/^for kernel_image in \/boot\/vmlinuz-\*; do$/,/^done$/p' > "$stage/kernel-check.sh"
grep -q 'dkms autoinstall' "$stage/kernel-check.sh"
grep -q 'modinfo.*vermagic' "$stage/kernel-check.sh"
git -C "$stage/source" show FETCH_HEAD:host-os/packages.list.chroot |
    grep -Ex 'linux-headers-amd64|zfs-dkms|zfsutils-linux' > "$stage/packages"
test "$(wc -l < "$stage/packages")" -eq 3

docker run --rm --mount "type=bind,src=$stage,dst=/proof,readonly" debian:trixie-slim bash -euc '
    export DEBIAN_FRONTEND=noninteractive
    sed -i "s/^Components: main$/Components: main contrib/" /etc/apt/sources.list.d/debian.sources
    apt-get update -qq
    mapfile -t packages </proof/packages
    apt-get install -y --no-install-recommends linux-image-amd64 "${packages[@]}"
    bash -eu /proof/kernel-check.sh
    command -v zpool
    dpkg-query -W linux-image-amd64 "${packages[@]}"
'
printf 'BBHYPER_OPENZFS_KERNEL_PACKAGE_OK %s\n' "$commit"

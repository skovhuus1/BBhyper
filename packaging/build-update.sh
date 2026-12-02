#!/bin/bash
set -euo pipefail

if [[ $# != 3 ]]; then
    echo "Usage: build-update.sh APPLIANCE_DIR OUTPUT_DIR VERSION" >&2
    exit 2
fi

root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
appliance=$(realpath -- "$1")
output=$(realpath -m -- "$2")
version=$3
if [[ ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+([+.-][A-Za-z0-9.+-]+)?$ ]]; then
    echo "Use a SemVer release version." >&2
    exit 2
fi
epoch=${SOURCE_DATE_EPOCH:-$(git -C "$root" log -1 --format=%ct)}
[[ $epoch =~ ^[0-9]+$ ]]

work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
stage="$work/rootfs"
install -d -m 0755 "$stage/usr/share/bbhyper/web" "$stage/usr/lib/bbhyper"
cp -a -- "$root/host-os/rootfs/." "$stage/"
# The signed compute binary provisions these additive runtime files. Keep the
# archive readable by the updater on nodes that predate VM transfer services.
rm -- "$stage/etc/systemd/system/bbhyper-vm-import@.service" \
    "$stage/etc/systemd/system/bbhyper-vm-export@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-verify@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-create@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-restore@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-check@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-check-fetch@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-check-remote@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-copy@.service" \
    "$stage/etc/systemd/system/bbhyper-backup-copy-remote@.service" \
    "$stage/etc/tmpfiles.d/bbhyper-disk-import.conf"
rmdir --ignore-fail-on-non-empty -- "$stage/etc/tmpfiles.d"
for binary in bbhyper bbhyper-agent bbhyper-compute bbhyper-release; do
    install -m 0755 "$appliance/$binary" "$stage/usr/lib/bbhyper/$binary"
done
cp -a -- "$appliance/web/." "$stage/usr/share/bbhyper/web/"
test -s "$stage/usr/share/bbhyper/web/index.html"
printf 'BBHyper %s\n' "$version" > "$stage/etc/bbhyper/version"
find "$stage" -type d -exec chmod 0755 {} +
find "$stage" -type f -exec chmod 0644 {} +
chmod 0755 "$stage/usr/lib/bbhyper/bbhyper" "$stage"/usr/lib/bbhyper/bbhyper-*

if [[ -n $(find "$stage" -type l -print -quit) ]]; then
    echo "Release package inputs must consist of regular files and directories." >&2
    exit 1
fi

mkdir -p -- "$output"
package=$(mktemp "$output/.bbhyper-update.XXXXXX")
trap 'rm -f -- "$package"; rm -rf -- "$work"' EXIT
tar --sort=name --mtime="@$epoch" --owner=0 --group=0 --numeric-owner --format=gnu \
    --zstd -cf "$package" -C "$stage" .
chmod 0644 "$package"
mv -T -- "$package" "$output/bbhyper-update-amd64.tar.zst"

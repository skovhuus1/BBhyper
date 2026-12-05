#!/bin/sh
set -efu

# The operator specifies a partition explicitly. Unrelated attached media is ignored.
part=
for arg in $(cat /proc/cmdline); do
    case "$arg" in
        bbhyper.join-partuuid=*)
            [ -z "$part" ] || exit 1
            part=${arg#*=}
            test -n "$part"
            ;;
    esac
done
[ -n "$part" ] || exit 0
case "$part" in
    *[!0-9a-fA-F-]*|-*|*-) exit 1 ;;
esac
test "${#part}" -ge 8
test "${#part}" -le 36
device="/dev/disk/by-partuuid/$(printf '%s' "$part" | tr '[:upper:]' '[:lower:]')"
test -b "$device"

mount_dir=$(mktemp -d /run/bbhyper-join.XXXXXX)
staging=
mounted=no
cleanup() {
    if [ -n "$staging" ]; then rm -f -- "$staging"; fi
    if [ "$mounted" = yes ]; then umount "$mount_dir"; fi
    rmdir "$mount_dir"
}
trap cleanup EXIT
mount -t vfat -o ro,nosuid,nodev,noexec "$device" "$mount_dir"
mounted=yes
profile="$mount_dir/bbhyper-management-join.json"
test -f "$profile"
test ! -L "$profile"
test "$(wc -c < "$profile")" -le 196608
staging=$(mktemp /target/etc/bbhyper/.installer-join.XXXXXX)
install -m 0600 "$profile" "$staging"
in-target /usr/lib/bbhyper/bbhyper-release stage-management-join --profile "${staging#/target}" --defer

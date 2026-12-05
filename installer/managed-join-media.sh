#!/bin/sh
set -efu

# The operator chooses the managed install menu or explicitly names a partition.
part=
prompt=no
pxe=no
pxe_boot=
for arg in $(cat /proc/cmdline); do
    case "$arg" in
        bbhyper.join=prompt) prompt=yes ;;
        bbhyper.pxe-url=*) pxe=yes ;;
        bbhyper.pxe-tpm=*)
            [ -z "$pxe_boot" ] || exit 1
            pxe_boot=${arg#*=}
            test -n "$pxe_boot"
            ;;
        bbhyper.join-partuuid=*)
            [ -z "$part" ] || exit 1
            part=${arg#*=}
            test -n "$part"
            ;;
    esac
done

if [ -n "$pxe_boot" ]; then
    test "$pxe" = yes
    test "$prompt" = no
    test -z "$part"
    in-target /usr/lib/bbhyper/bbhyper-release fetch-pxe-tpm-join --boot-config "$pxe_boot" --defer
    exit 0
fi

copy_registration_code() {
    # Only the managed-install boot choice opts in to a provisioning disk.
    # Ignore ordinary disks, writable USB media and ambiguous labels.
    device=
    for candidate in $(blkid -c /dev/null -t LABEL=BBHJOIN -o device 2>/dev/null || true); do
        [ -b "$candidate" ] || continue
        block=${candidate##*/}
        sysfs=$(readlink -f "/sys/class/block/$block") || continue
        case "$sysfs" in */usb[0-9]*/*) ;; *) continue ;; esac
        [ "$(cat "/sys/class/block/$block/ro" 2>/dev/null || true)" = 1 ] || continue
        [ -z "$device" ] || return 1
        device=$candidate
    done
    [ -n "$device" ] || return 1
    mount_dir=$(mktemp -d /run/bbhyper-registration.XXXXXX) || return 1
    copied=no
    if mount -t vfat -o ro,nosuid,nodev,noexec "$device" "$mount_dir"; then
        key="$mount_dir/BBHJOIN.KEY"
        if [ -f "$key" ] && [ ! -L "$key" ] && [ -s "$key" ] && [ "$(wc -c < "$key")" -le 1200 ] &&
            install -m 0600 "$key" "$1"; then
            copied=yes
        fi
        umount "$mount_dir"
    fi
    rmdir "$mount_dir"
    [ "$copied" = yes ]
}

allow_media=$prompt
if [ -z "$part" ] && [ -f /run/bbhyper-installer/guided ] &&
    { [ -f /target/etc/bbhyper/compute-only ] || [ -f /target/etc/bbhyper/backup-only ] ||
      [ -f /target/etc/bbhyper/quorum-only ]; }; then
    prompt=yes
fi
if [ "$prompt" = yes ]; then
    test -z "$part"
    . /usr/share/debconf/confmodule
    db_x_loadtemplatefile /usr/share/bbhyper-installer/guided.templates d-i
    if [ -f /run/bbhyper-installer/guided ]; then
        db_get debian-installer/locale
        case "$RET" in
            da_DK.UTF-8) language=da ;;
            *) language=en ;;
        esac
        db_register debian-installer/language debconf/language
        db_set debconf/language "$language"
    fi
    db_settitle bbhyper/setup/title
    system_uuid=$(cat /sys/class/dmi/id/product_uuid 2>/dev/null || true)
    version=$(sed -n 's/^BBHyper //p' /target/etc/bbhyper/version)
    db_subst bbhyper/setup/join-code SYSTEM_UUID "${system_uuid:-Unknown}"
    db_subst bbhyper/setup/join-code VERSION "$version"
    code_file=$(mktemp /run/bbhyper-pairing.XXXXXX)
    trap 'rm -f -- "$code_file"' EXIT
    if [ "$allow_media" = yes ] && [ "$pxe" = no ] && copy_registration_code "$code_file"; then
        if in-target /usr/lib/bbhyper/bbhyper-release fetch-management-join --code-file "$code_file" --defer; then
            exit 0
        fi
        : > "$code_file"
        db_fset bbhyper/setup/join-retry seen false
        db_input critical bbhyper/setup/join-retry || true
        db_go || exit 0
    fi
    while :; do
        db_fset bbhyper/setup/join-code seen false
        db_input critical bbhyper/setup/join-code || true
        db_go || exit 0
        db_get bbhyper/setup/join-code
        code=$RET
        db_set bbhyper/setup/join-code ""
        db_reset bbhyper/setup/join-code
        if [ -z "$code" ]; then exit 0; fi
        printf '%s' "$code" > "$code_file"
        unset code RET
        if in-target /usr/lib/bbhyper/bbhyper-release fetch-management-join --code-file "$code_file" --defer; then
            db_input critical bbhyper/setup/join-staged || true
            db_go || true
            exit 0
        fi
        : > "$code_file"
        db_fset bbhyper/setup/join-retry seen false
        db_input critical bbhyper/setup/join-retry || true
        db_go || exit 0
    done
fi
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

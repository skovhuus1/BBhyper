#!/bin/sh
set -eu
umask 077

. /usr/share/debconf/confmodule
export LC_ALL=C

debconf-loadtemplate d-i /usr/share/bbhyper-installer/storage.templates

work=$(mktemp -d /tmp/bbh-install-disks.XXXXXX)
trap 'rm -rf -- "$work"' EXIT
list-devices disk > "$work/candidates"
touch "$work/disks"

disk_state() {
    local device node partition
    device=$1
    node=${device##*/}
    for partition in "/sys/class/block/$node/"*/partition; do
        if [ -f "$partition" ]; then
            printf '%s\n' partitions
            return
        fi
    done
    if blkid -p -s TYPE -s PTTYPE -o export "$device" >/dev/null 2>&1; then
        printf '%s\n' signature
    elif [ "$?" -eq 2 ]; then
        printf '%s\n' no-signature
    else
        printf '%s\n' unknown
    fi
}

resolve_disk() {
    local device
    case "$1" in /dev/*) ;; *) return 1 ;; esac
    device=$(readlink -f -- "$1") || return 1
    [ -b "$device" ] || return 1
    printf '%s\n' "$device"
}

while IFS= read -r name; do
    if device=$(resolve_disk "$name"); then
        if ! grep -Fxq -- "$device" "$work/disks" 2>/dev/null; then
            printf '%s\n' "$device" >> "$work/disks"
            node=${device##*/}
            cat "/sys/class/block/$node/diskseq" > "$work/$node.seq" 2>/dev/null || true
            disk_state "$device" > "$work/$node.state"
        fi
    fi
done < "$work/candidates"

reject_installation() {
    db_subst bbhyper-installer/storage-rejected REASON "$1" || true
    db_fset bbhyper-installer/storage-rejected seen false || true
    db_input critical bbhyper-installer/storage-rejected || true
    db_go || true
    logger -t bbh-storage-preflight -- "Installation stopped: $1"
    exit 1
}

media=$(awk '$2 == "/cdrom" { print $1; exit }' /proc/mounts)
media=$(resolve_disk "$media" || true)
if [ -n "$media" ] && [ -f "/sys/class/block/${media##*/}/partition" ]; then
    physical=$(readlink -f "/sys/class/block/${media##*/}")
    physical=${physical%/*}
    media=/dev/${physical##*/}
fi

guided_dir=/run/bbhyper-installer
raid_plan=$guided_dir/raid-plan
guided_disk=
guided_mirror=
guided_targets=
raid_fresh=false
if [ -f "$guided_dir/guided" ]; then
    debconf-loadtemplate d-i /usr/share/bbhyper-installer/guided.templates
    db_settitle bbhyper/setup/title
    . /usr/lib/bbhyper-installer/guided-raid.sh
fi
if [ -f "$guided_dir/guided" ] && [ -f "$raid_plan" ]; then
    read -r guided_disk guided_seq guided_mirror mirror_seq filesystem < "$raid_plan" ||
        reject_installation 'The confirmed RAID plan could not be read.'
    guided_targets="$guided_disk $guided_mirror"
    [ -n "$guided_disk" ] && [ -n "$guided_mirror" ] && [ "$guided_disk" != "$guided_mirror" ] ||
        reject_installation 'The confirmed RAID plan does not contain two distinct disks.'
elif [ -f "$guided_dir/guided" ]; then
    firmware=BIOS
    [ ! -d /sys/firmware/efi ] || firmware=UEFI
    memory=$(awk '/^MemTotal:/ { printf "%.0f MiB", $2 / 1024; exit }' /proc/meminfo)
    virtualization=$(awk '/^flags[[:space:]]*:/ {
        for (i = 2; i <= NF; i++) if ($i == "vmx" || $i == "svm") { print $i; exit }
    }' /proc/cpuinfo)
    db_subst bbhyper/setup/disk FIRMWARE "$firmware"
    db_subst bbhyper/setup/disk MEMORY "${memory:-unknown}"
    db_subst bbhyper/setup/disk VIRTUALIZATION "${virtualization:-not detected}"

    devices=
    labels=
    touch "$work/guided-disks"
    while IFS= read -r device; do
        [ "$device" != "$media" ] && [ "$(blockdev --getro "$device")" = 0 ] || continue
        seq=$(cat "$work/${device##*/}.seq")
        [ -n "$seq" ] || continue
        case "$device" in *[!a-zA-Z0-9_./-]*) continue ;; esac
        bytes=$(blockdev --getsize64 "$device")
        size=$(awk -v bytes="$bytes" 'BEGIN { printf "%.1f GiB", bytes / 1073741824 }')
        case "$(cat "$work/${device##*/}.state")" in
            no-signature) state='empty' ;;
            signature|partitions) state='existing data' ;;
            *) state='unknown storage' ;;
        esac
        devices="${devices:+$devices, }$device"
        labels="${labels:+$labels, }$device  $size  ($state)"
        printf '%s\n' "$device" >> "$work/guided-disks"
    done < "$work/disks"
    [ -n "$devices" ] || reject_installation 'No writable system disk was detected apart from the installation media.'
    db_subst bbhyper/setup/disk DEVICES "$devices"
    db_subst bbhyper/setup/disk DISKS "$labels"

    filesystems=ext4
    filesystem_labels=ext4
    for formatter in /lib/partman/commit.d/*format_xfs; do
        if [ -x "$formatter" ] && command -v mkfs.xfs >/dev/null &&
            { grep -qw xfs /proc/filesystems || modprobe xfs 2>/dev/null; }; then
            filesystems='ext4, xfs'
            filesystem_labels='ext4, XFS'
            break
        fi
    done
    db_subst bbhyper/setup/filesystem FILESYSTEMS "$filesystems"
    db_subst bbhyper/setup/filesystem FILESYSTEM_LABELS "$filesystem_labels"
    db_set bbhyper/setup/filesystem ext4

    while :; do
        db_capb
        db_set bbhyper/setup/disk abort
        db_fset bbhyper/setup/disk seen false
        db_input critical bbhyper/setup/disk
        db_go
        db_get bbhyper/setup/disk
        [ "$RET" != abort ] || reject_installation 'Installation cancelled before applying changes to storage.'
        guided_disk=$RET
        if ! grep -Fxq -- "$guided_disk" "$work/guided-disks"; then
            reject_installation 'The selected system disk was not available.'
        fi
        guided_seq=$(cat "$work/${guided_disk##*/}.seq")
        [ -n "$guided_seq" ] || reject_installation 'The selected disk has no stable identity for this boot.'

        db_capb backup
        guided_mirror=
        mirrors=
        if command -v auto-raidcfg >/dev/null &&
            command -v mdadm >/dev/null && raid_geometry "$guided_disk" >/dev/null; then
            while IFS= read -r device; do
                if raid_pair_compatible "$guided_disk" "$device"; then
                    mirrors="${mirrors:+$mirrors, }$device"
                fi
            done < "$work/guided-disks"
        fi
        if [ -n "$mirrors" ]; then
            db_set bbhyper/setup/disk-layout single
            db_fset bbhyper/setup/disk-layout seen false
            db_input critical bbhyper/setup/disk-layout
            if ! db_go; then continue; fi
            db_get bbhyper/setup/disk-layout
            case "$RET" in
                single) ;;
                raid1)
                    db_subst bbhyper/setup/mirror-disk DEVICES "$mirrors"
                    db_subst bbhyper/setup/mirror-disk PRIMARY "$guided_disk"
                    db_set bbhyper/setup/mirror-disk "${mirrors%%,*}"
                    db_fset bbhyper/setup/mirror-disk seen false
                    db_input critical bbhyper/setup/mirror-disk
                    if ! db_go; then continue; fi
                    db_get bbhyper/setup/mirror-disk
                    guided_mirror=$RET
                    if ! grep -Fxq -- "$guided_mirror" "$work/guided-disks" ||
                        ! raid_pair_compatible "$guided_disk" "$guided_mirror"; then
                        reject_installation 'The second system disk is no longer available for the mirror.'
                    fi
                    mirror_seq=$(cat "$work/${guided_mirror##*/}.seq")
                    ;;
                *) reject_installation 'The requested disk layout is not supported.' ;;
            esac
        fi

        db_fset bbhyper/setup/filesystem seen false
        db_input critical bbhyper/setup/filesystem
        if ! db_go; then continue; fi
        db_get bbhyper/setup/filesystem
        filesystem=$RET
        case "$filesystem" in
            ext4) ;;
            xfs)
                [ "$filesystems" = 'ext4, xfs' ] ||
                    reject_installation 'XFS is not available in the running installer.'
                ;;
            *) reject_installation 'The requested system filesystem is not supported.' ;;
        esac

        guided_targets="$guided_disk${guided_mirror:+ $guided_mirror}"
        if [ -n "$guided_mirror" ]; then
            confirmation=bbhyper/setup/confirm-mirror
            db_subst "$confirmation" DISKS "$guided_targets"
        else
            confirmation=bbhyper/setup/confirm-disk
            db_subst "$confirmation" DISK "$guided_disk"
        fi
        db_subst "$confirmation" FILESYSTEM "$filesystem"
        db_reset "$confirmation"
        db_fset "$confirmation" seen false
        db_input critical "$confirmation"
        if ! db_go; then continue; fi
        db_get "$confirmation"
        if [ "$RET" = "$guided_targets" ]; then break; fi
        db_capb
        db_fset bbhyper/setup/invalid-disk-confirmation seen false
        db_input critical bbhyper/setup/invalid-disk-confirmation
        db_go
    done
    [ -z "$guided_mirror" ] || raid_fresh=true
    db_set partman/default_filesystem "$filesystem"
    db_fset partman/default_filesystem seen true
    db_set partman-auto/disk "$guided_targets"
    db_fset partman-auto/disk seen true
    db_set grub-installer/bootdev "$guided_targets"
    db_fset grub-installer/bootdev seen true
fi

db_get auto-install/enable || RET=false
if [ "$RET" = true ] || [ -n "$guided_disk" ]; then
    db_get partman-auto/disk || RET=
    targets=$RET
    db_get bbhyper-installer/overwrite-disks || RET=
    overwrites=$RET
    [ -n "$targets" ] || reject_installation 'The automatic profile did not specify a target disk.'
    admitted=/var/lib/partman/bbh-storage-targets
    touch "$work/approved" "$work/targets" "$work/admitted"
    if [ -n "$guided_disk" ]; then
        [ "$targets" = "$guided_targets" ] || reject_installation 'The requested system disks changed.'
        [ "$guided_seq" = "$(cat "/sys/class/block/${guided_disk##*/}/diskseq" 2>/dev/null || true)" ] ||
            reject_installation 'The selected system disk was replaced after confirmation.'
        printf '%s\n' "$guided_disk" >> "$work/approved"
        if [ -n "$guided_mirror" ]; then
            [ -n "$mirror_seq" ] &&
                [ "$mirror_seq" = "$(cat "/sys/class/block/${guided_mirror##*/}/diskseq" 2>/dev/null || true)" ] ||
                reject_installation 'The second system disk was replaced after confirmation.'
            if [ "$raid_fresh" = true ] && ! raid_pair_compatible "$guided_disk" "$guided_mirror"; then
                reject_installation 'The confirmed RAID disks changed before partitioning.'
            fi
            printf '%s\n' "$guided_mirror" >> "$work/approved"
        fi
    fi
    selected=
    set -f
    for name in $overwrites; do
        case "$name" in /dev/disk/by-id/*) ;; *) reject_installation "Unstable overwrite identifier: $name" ;; esac
        if ! device=$(resolve_disk "$name") || ! grep -Fxq -- "$device" "$work/disks"; then
            reject_installation "An overwrite identifier did not resolve to a detected disk: $name"
        fi
        [ "$device" != "$media" ] || reject_installation 'The installation media cannot be a system disk.'
        printf '%s\n' "$device" >> "$work/approved"
    done
    for name in $targets; do
        if ! device=$(resolve_disk "$name") || ! grep -Fxq -- "$device" "$work/disks"; then
            reject_installation "The automatic target is not a detected whole disk: $name"
        fi
        [ "$device" != "$media" ] || reject_installation 'The installation media cannot be a system disk.'
        seq=$(cat "/sys/class/block/${device##*/}/diskseq" 2>/dev/null || true)
        if [ -z "$seq" ] || [ "$seq" != "$(cat "$work/${device##*/}.seq")" ]; then
            reject_installation "The target identity changed or could not be verified: $name"
        fi
        identity="$seq $device"
        state=$(cat "$work/${device##*/}.state")
        if [ "$state" != no-signature ] && ! grep -Fxq -- "$device" "$work/approved" &&
            ! { [ "$state" != unknown ] && grep -Fxq -- "$identity" "$admitted" 2>/dev/null; }; then
            reject_installation "The target has detected or unreadable storage and needs explicit approval: $name"
        fi
        if [ "$(blockdev --getro "$device")" != 0 ]; then
            reject_installation "The target disk is read-only: $name"
        fi
        if ! grep -Fxq -- "$device" "$work/targets"; then
            printf '%s\n' "$device" >> "$work/targets"
            printf '%s\n' "$identity" >> "$work/admitted"
            selected="${selected:+$selected }$device"
        fi
    done
    set +f
    [ -n "$selected" ] || reject_installation 'The automatic profile did not specify a target disk.'
    while IFS= read -r device; do
        grep -Fxq -- "$device" "$work/targets" || reject_installation "An overwrite identifier did not match a selected disk: $device"
    done < "$work/approved"
    while IFS= read -r device; do
        if ! grep -Fxq -- "$device" "$work/targets"; then
            if [ -n "$guided_mirror" ] && raid1_member_array "$device" "$guided_disk" "$guided_mirror"; then
                continue
            fi
            if ! blockdev --setro "$device" || [ "$(blockdev --getro "$device")" != 1 ]; then
                reject_installation "The installer could not protect an unselected disk: $device"
            fi
            logger -t bbh-storage-preflight -- "Protected unselected disk $device"
        fi
    done < "$work/disks"
    if [ "$raid_fresh" = true ]; then
        configure_raid1 "$guided_disk" "$guided_mirror" "$filesystem"
        printf '%s %s %s %s %s\n' "$guided_disk" "$guided_seq" "$guided_mirror" "$mirror_seq" "$filesystem" > "$raid_plan"
    fi
    db_set partman-auto/disk "$selected"
    # A retry may see partitions created earlier in this boot. The kernel's
    # disk sequence prevents treating a replacement disk as the same target.
    mv -f -- "$work/admitted" "$admitted"
    exit 0
fi

db_get debian-installer/locale || RET=
case "$RET" in
    da|da_*|da.*)
        existing='eksisterende lager'
        no_signature='ingen lagersignatur registreret'
        unidentified='lagertype ukendt'
        no_disks='Ingen installationsdiske registreret'
        unreported='ikke registreret'
        ;;
    *)
        existing='existing storage'
        no_signature='no storage signature detected'
        unidentified='storage could not be identified'
        no_disks='No installation disks detected'
        unreported='not reported'
        ;;
esac
while IFS= read -r device; do
    node=${device##*/}
    state=$(cat "$work/$node.state")
    case "$state" in
        partitions|signature) state=$existing ;;
        no-signature) state=$no_signature ;;
        *) state=$unidentified ;;
    esac
    bytes=$(blockdev --getsize64 "$device" 2>/dev/null || true)
    size=$(printf '%s\n' "$bytes" | awk '$1 > 0 {printf ", %.1f GiB", $1 / 1073741824}')
    serial=$(udevadm info -q property -n "$device" 2>/dev/null |
        awk '/^ID_SERIAL_SHORT=/ { short_id=substr($0,17) } /^ID_SERIAL=/ { full_id=substr($0,11) }
             END { print short_id != "" ? short_id : full_id }' | tr -cd '[:print:]' | cut -c1-96)
    printf '%s%s%s (%s)\n' "$device" "$size" "${serial:+, $serial}" "$state"
done < "$work/disks" > "$work/overview"
if [ ! -s "$work/overview" ]; then
    printf '%s\n' "$no_disks" > "$work/overview"
fi

firmware=Legacy
if [ -d /sys/firmware/efi ]; then
    firmware=UEFI
fi
memory=$(awk '/^MemTotal:/ { printf "%.0f MiB", $2 / 1024; exit }' /proc/meminfo)
virtualization=$(awk '/^flags[[:space:]]*:/ {
    for (i = 2; i <= NF; i++) if ($i == "vmx" || $i == "svm") { print $i; exit }
}' /proc/cpuinfo)
network_count=0
for interface in /sys/class/net/*; do
    if [ -e "$interface" ] && [ "${interface##*/}" != lo ]; then
        network_count=$((network_count + 1))
    fi
done

db_capb backup align escape
db_subst bbhyper-installer/storage-overview ARCHITECTURE "$(uname -m)"
db_subst bbhyper-installer/storage-overview FIRMWARE "$firmware"
db_subst bbhyper-installer/storage-overview MEMORY "${memory:-$unreported}"
db_subst bbhyper-installer/storage-overview NETWORK_COUNT "$network_count"
db_subst bbhyper-installer/storage-overview VIRTUALIZATION "${virtualization:-$unreported}"
db_subst bbhyper-installer/storage-overview DISKS "$(awk '{ if (NR > 1) printf "\\n"; gsub(/\\/, "\\\\\\\\"); printf "%s", $0 }' "$work/overview")"
db_fset bbhyper-installer/storage-overview seen false
result=0
if db_input critical bbhyper-installer/storage-overview; then
    db_go || result=$?
fi
db_capb backup align
exit "$result"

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

db_get auto-install/enable || RET=false
if [ "$RET" = true ]; then
    db_get partman-auto/disk || RET=
    targets=$RET
    db_get bbhyper-installer/overwrite-disks || RET=
    overwrites=$RET
    [ -n "$targets" ] || reject_installation 'The automatic profile did not specify a target disk.'
    admitted=/var/lib/partman/bbh-storage-targets
    touch "$work/approved" "$work/targets" "$work/admitted"
    selected=
    set -f
    for name in $overwrites; do
        case "$name" in /dev/disk/by-id/*) ;; *) reject_installation "Unstable overwrite identifier: $name" ;; esac
        if ! device=$(resolve_disk "$name") || ! grep -Fxq -- "$device" "$work/disks"; then
            reject_installation "An overwrite identifier did not resolve to a detected disk: $name"
        fi
        printf '%s\n' "$device" >> "$work/approved"
    done
    for name in $targets; do
        if ! device=$(resolve_disk "$name") || ! grep -Fxq -- "$device" "$work/disks"; then
            reject_installation "The automatic target is not a detected whole disk: $name"
        fi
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
            if ! blockdev --setro "$device" || [ "$(blockdev --getro "$device")" != 1 ]; then
                reject_installation "The installer could not protect an unselected disk: $device"
            fi
            logger -t bbh-storage-preflight -- "Protected unselected disk $device"
        fi
    done < "$work/disks"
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

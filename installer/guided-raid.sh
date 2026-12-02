# Sourced by the guided storage preflight after partitioning components load.

raid_geometry() {
    local device node bytes sector link wwid
    device=$1
    node=${device##*/}
    [ "$device" != "$media" ] && [ "$(blockdev --getro "$device")" = 0 ] || return 1
    [ "$(disk_state "$device")" = no-signature ] || return 1
    for link in "/sys/class/block/$node/holders/"* "/sys/class/block/$node/slaves/"*; do
        [ ! -e "$link" ] || return 1
    done
    [ "$(cat "/sys/class/block/$node/removable" 2>/dev/null)" = 0 ] || return 1
    bytes=$(blockdev --getsize64 "$device") || return 1
    sector=$(blockdev --getss "$device") || return 1
    [ "$bytes" -ge 10737418240 ] || return 1
    wwid=$(cat "/sys/class/block/$node/wwid" "/sys/class/block/$node/device/wwid" 2>/dev/null |
        awk 'NF { print $1; exit }')
    printf '%s %s %s\n' "$bytes" "$sector" "${wwid:--}"
}

raid_pair_compatible() {
    local geometry_a geometry_b
    [ "$1" != "$2" ] || return 1
    geometry_a=$(raid_geometry "$1") && geometry_b=$(raid_geometry "$2") || return 1
    [ "${geometry_a% *}" = "${geometry_b% *}" ] || return 1
    [ "${geometry_a##* }" = - ] || [ "${geometry_a##* }" != "${geometry_b##* }" ]
}

raid_partition() {
    case "$1" in
        *[0-9]) printf '%sp%s' "$1" "$2" ;;
        *) printf '%s%s' "$1" "$2" ;;
    esac
}

raid1_member_array() {
    local node partition expected actual member
    node=${1##*/}
    [ "$(cat "/sys/class/block/$node/md/level" 2>/dev/null)" = raid1 ] || return 1
    actual=$(printf '%s\n' "/sys/class/block/$node/slaves/"* | sed 's@.*/@@' | sort)
    for partition in 2 3; do
        member=$(raid_partition "$2" "$partition")
        expected=${member##*/}
        member=$(raid_partition "$3" "$partition")
        expected=$(printf '%s\n' "$expected" "${member##*/}" | sort)
        [ "$actual" != "$expected" ] || return 0
    done
    return 1
}

configure_raid1() {
    local boot_partition recipe members swap_members
    if [ -d /sys/firmware/efi ]; then
        boot_partition='512 512 512 free $primary{ } method{ efi } format{ } .'
        db_set grub-installer/force-efi-extra-removable true
        db_fset grub-installer/force-efi-extra-removable seen true
    else
        boot_partition='2 2 2 free $primary{ } method{ biosgrub } .'
    fi
    # GPT fixes the partition numbers used by the array recipe.
    recipe="bbhyper-raid :: $boot_partition"' 8400 10000 -1 raid $primary{ } method{ raid } . 768 768 768 raid $primary{ } method{ raid } .'
    members="$(raid_partition "$1" 2)#$(raid_partition "$2" 2)"
    swap_members="$(raid_partition "$1" 3)#$(raid_partition "$2" 3)"
    db_set partman-partitioning/choose_label gpt
    db_fset partman-partitioning/choose_label seen true
    db_set partman-partitioning/default_label gpt
    db_set partman-auto/method raid
    db_set partman-auto/expert_recipe "$recipe"
    db_set partman-auto-raid/recipe "1 2 0 $3 / $members . 1 2 0 swap - $swap_members ."
    db_set partman-md/confirm true
    db_fset partman-md/confirm seen true
    # The installer normally registers this alias later in md-devices.
    # The user has already confirmed both disk paths before reaching this step.
    db_register partman-md/confirm partman-md/confirm_nooverwrite
    db_set partman-md/confirm_nooverwrite true
    db_fset partman-md/confirm_nooverwrite seen true
    db_set partman-md/confirm_nochanges true
    db_fset partman-md/confirm_nochanges seen true
}

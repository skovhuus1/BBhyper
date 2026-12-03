#!/usr/bin/env bash
set -euo pipefail

[[ "$#" == 1 && "$(id -u)" == 0 && "${BBHYPER_TEST_MULTIPATH:-}" == 1 ]]
test_binary=$(realpath -- "$1")
test -x "$test_binary"
if [[ -d /sys/module/scsi_debug ]] || grep -qs '^mpath-' /sys/class/block/dm-*/dm/uuid; then
    echo 'The multipath test requires a disposable host without existing multipath maps.' >&2
    exit 1
fi

fixture=$(mktemp -d)
started=$(date --iso-8601=seconds)
if [[ -e /etc/multipath.conf ]]; then cp -a -- /etc/multipath.conf "$fixture/config"; fi
was_active=$(systemctl is-active multipathd.service || true)
socket_active=$(systemctl is-active multipathd.socket || true)
cleanup() {
    local result=$?
    if (( result != 0 )); then
        multipathd -k'show maps json' || true
        journalctl -u multipathd.service --since "$started" --no-pager -n 55 || true
        journalctl -k --since "$started" --no-pager -n 55 || true
    fi
    systemctl stop multipathd.socket multipathd.service || true
    if [[ -s "$fixture/map" ]]; then
        read -r map_name < "$fixture/map"
        read -r wwid < "$fixture/map-wwid"
        multipath -f "$map_name" || true
        multipath -w "$wwid" || true
    fi
    modprobe -r scsi_debug || true
    if [[ -e "$fixture/config" ]]; then cp -a -- "$fixture/config" /etc/multipath.conf; else rm -f /etc/multipath.conf; fi
    if [[ "$socket_active" == active ]]; then systemctl start multipathd.socket; fi
    if [[ "$was_active" == active ]]; then systemctl start multipathd.service; fi
    rm -rf -- "$fixture"
}
trap cleanup EXIT

systemctl stop multipathd.socket multipathd.service
modprobe dm_multipath
modprobe scsi_dh_alua
modprobe scsi_debug add_host=3 num_tgts=1 max_luns=1 vpd_use_hostno=0 dev_size_mb=16
udevadm settle --timeout=10

devices=()
for model in /sys/class/block/sd*/device/model; do
    [[ -r "$model" ]] && [[ "$(cat "$model")" == scsi_debug* ]] || continue
    path=${model%/device/model}
    path=${path##*/}
    [[ "$path" =~ ^sd[a-z]+$ ]] || exit 1
    devices+=("$path")
done
[[ "${#devices[@]}" == 3 ]]

# scsi_debug cycles the ALUA access state by host number. Use both active paths.
for attempt in {1..50}; do
    paths=()
    standby=()
    for path in "${devices[@]}"; do
        access=$(cat "/sys/class/block/$path/device/access_state" 2>/dev/null || true)
        case "$access" in
            active/optimized|active/non-optimized) paths+=("$path") ;;
            standby) standby+=("$path") ;;
        esac
    done
    if [[ "${#paths[@]}" == 2 && "${#standby[@]}" == 1 ]]; then break; fi
    sleep 0.2
done
[[ "${#paths[@]}" == 2 && "${#standby[@]}" == 1 ]]
printf 'Active ALUA fixture paths: %s %s\n' "${paths[0]}" "${paths[1]}"
printf '1\n' > "/sys/class/block/${standby[0]}/device/delete"
udevadm settle --timeout=10

cat > /etc/multipath.conf <<CONFIG
defaults {
    find_multipaths greedy
    user_friendly_names no
    path_grouping_policy multibus
    path_checker tur
    polling_interval 1
    no_path_retry fail
}
blacklist {
    devnode ".*"
}
blacklist_exceptions {
    devnode "^(${paths[0]}|${paths[1]})$"
}
CONFIG
for tool in /usr/lib/udev/scsi_id /lib/udev/scsi_id; do
    if [[ -x "$tool" ]]; then
        "$tool" --whitelisted --device "/dev/${paths[0]}" > "$fixture/wwid"
        [[ -s "$fixture/wwid" ]]
        [[ "$("$tool" --whitelisted --device "/dev/${paths[1]}")" == "$(cat "$fixture/wwid")" ]]
        break
    fi
done
[[ -s "$fixture/wwid" ]]
systemctl start multipathd.socket multipathd.service
multipath "/dev/${paths[0]}"
udevadm settle --timeout=10
for attempt in {1..50}; do
    for map in /sys/class/block/dm-*/dm; do
        [[ -r "$map/uuid" && -e "$map/../slaves/${paths[0]}" && -e "$map/../slaves/${paths[1]}" ]] || continue
        read -r uuid < "$map/uuid"
        [[ "$uuid" == mpath-* ]] || continue
        printf '%s\n' "${uuid#mpath-}" > "$fixture/map-wwid"
        cat "$map/name" > "$fixture/map"
        break 2
    done
    sleep 0.2
done
[[ -s "$fixture/map" ]]
"$test_binary" -test.v -test.run '^TestNativeMultipathContinuesIOAfterPathLoss$' -test.timeout 2m

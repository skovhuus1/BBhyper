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
if [[ -e /etc/multipath.conf ]]; then cp -a -- /etc/multipath.conf "$fixture/config"; fi
was_active=$(systemctl is-active multipathd.service || true)
socket_active=$(systemctl is-active multipathd.socket || true)
cleanup() {
    systemctl stop multipathd.socket multipathd.service || true
    if [[ -s "$fixture/wwid" ]]; then
        read -r wwid < "$fixture/wwid"
        multipath -f "$wwid" || true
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
modprobe scsi_debug add_host=2 num_tgts=1 max_luns=1 vpd_use_hostno=0 dev_size_mb=16
udevadm settle --timeout=10

paths=()
for model in /sys/class/block/sd*/device/model; do
    [[ -r "$model" ]] && [[ "$(cat "$model")" == scsi_debug* ]] || continue
    path=${model%/device/model}
    path=${path##*/}
    [[ "$path" =~ ^sd[a-z]+$ ]] || exit 1
    paths+=("$path")
done
[[ "${#paths[@]}" == 2 ]]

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
"$test_binary" -test.v -test.run '^TestNativeMultipathContinuesIOAfterPathLoss$' -test.timeout 2m

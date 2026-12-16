#!/bin/bash
set -euo pipefail

if (( $# != 5 && $# != 6 )); then
    echo "Usage: $0 ISO MEDIA_PROBE CONSOLE_PROBE GRAPHICAL_GUEST MINIO [HOTPLUG_GUEST]" >&2
    exit 2
fi

inputs=()
for path in "$@"; do
    file=$(realpath -e -- "$path")
    if [[ ! -s $file || ! -f $file ]]; then
        printf 'Missing test input: %s\n' "$path" >&2
        exit 2
    fi
    inputs+=("$file")
done

tests=$(cd -- "$(dirname -- "$0")" && pwd -P)
logs=$(mktemp -d)
trap 'rm -rf -- "$logs"' EXIT

cancel_checks() {
    local status=$1 pid
    local -a running
    trap '' INT TERM
    mapfile -t running < <(jobs -p)
    for pid in "${running[@]}"; do
        kill -TERM -- "-$pid" 2>/dev/null || true
    done
    wait || true
    exit "$status"
}
trap 'cancel_checks 130' INT
trap 'cancel_checks 143' TERM

run_lane() {
    # Keep the installer and its children in this worker's process group.
    set +m
    trap 'exit 143' TERM
    local role compute backup quorum lxc minio hotplug offsite status start
    local -a args
    for role in "$@"; do
        compute=0 backup=0 quorum=0 lxc=0 minio= hotplug= offsite=
        args=("${inputs[0]}")
        case "$role" in
            all-in-one)
                lxc=1
                args+=("${inputs[@]:1:3}"); minio=${inputs[4]}; hotplug=${inputs[5]:-}
                offsite=${BBHYPER_TEST_INSTALLED_OFFSITE_DISK_RESTORE:-}
                ;;
            compute) compute=1 ;;
            backup) backup=1 ;;
            quorum) quorum=1 ;;
        esac

        printf 'Starting installed check: %s\n' "$role"
        status=0
        start=$SECONDS
        shell=(bash)
        if [[ $role == compute ]]; then shell=(unshare --net bash); fi
        BBHYPER_TEST_COMPUTE_ROLE=$compute BBHYPER_TEST_BACKUP_ROLE=$backup BBHYPER_TEST_QUORUM_ROLE=$quorum \
            BBHYPER_TEST_MANAGED_JOIN_MEDIA=1 BBHYPER_TEST_INSTALLED_S3_MINIO=$minio BBHYPER_TEST_INSTALLED_HOTPLUG_GUEST=$hotplug \
            BBHYPER_TEST_INSTALLED_OFFSITE_DISK_RESTORE=$offsite BBHYPER_TEST_INSTALLED_LXC=$lxc \
            "${shell[@]}" "$tests/iso_install_smoke.sh" "${args[@]}" > "$logs/$role.log" 2>&1 || status=$?
        printf '%d %d\n' "$status" "$((SECONDS - start))" > "$logs/$role.result"
    done
}

cpus=$(nproc) || cpus=0
memory=$(awk '$1 == "MemAvailable:" { print $2; exit }' /proc/meminfo) || memory=0
disk=$(df -Pk -- "${TMPDIR:-/tmp}" | awk 'NR == 2 { print $4 }') || disk=0
roles=(all-in-one compute backup quorum)
workers=()
set -m
if (( cpus >= 4 && ${memory:-0} >= 7 * 1024 * 1024 && ${disk:-0} >= 12 * 1024 * 1024 )); then
    echo 'Running the installed role checks in parallel.'
    run_lane all-in-one &
    workers+=("$!")
    run_lane compute backup quorum &
    workers+=("$!")
else
    echo 'Running the installed role checks sequentially on this runner.'
    run_lane "${roles[@]}" &
    workers+=("$!")
fi

result=0
for pid in "${workers[@]}"; do
    wait "$pid" || result=1
done
for role in "${roles[@]}"; do
    printf '\nInstalled check: %s\n' "$role"
    if [[ -f $logs/$role.log ]]; then cat -- "$logs/$role.log"; fi
    if [[ -f $logs/$role.result ]]; then
        read -r status duration < "$logs/$role.result"
        printf 'BBHYPER_INSTALLED_CHECK_RESULT %s %d %ds\n' "$role" "$status" "$duration"
        if (( status != 0 )); then result=1; fi
    else
        printf 'Missing result for installed check: %s\n' "$role" >&2
        result=1
    fi
done
if ((result == 0)); then
    zfs_ids=()
    for role in compute backup quorum; do
        first=$(sed -nE "s/.*BBHYPER_INSTALLED_ZFS_HOST_ID $role ([0-9a-f]{8}) first-boot.*/\1/p" "$logs/$role.log" | sort -u)
        reboot=$(sed -nE "s/.*BBHYPER_INSTALLED_ZFS_HOST_ID $role ([0-9a-f]{8}) reboot.*/\1/p" "$logs/$role.log" | sort -u)
        if [[ ! $first =~ ^[0-9a-f]{8}$ || $first == 00000000 || $first != "$reboot" ]]; then
            printf 'The %s installation did not retain one OpenZFS hostid.\n' "$role" >&2
            result=1
        fi
        zfs_ids+=("$first")
    done
    if ((result == 0)) && [[ $(printf '%s\n' "${zfs_ids[@]}" | sort -u | wc -l) -ne ${#zfs_ids[@]} ]]; then
        printf 'The installed BBHyper hosts share an OpenZFS hostid.\n' >&2
        result=1
    fi
    if ((result == 0)); then echo BBHYPER_INSTALLED_ZFS_HOST_IDS_DISTINCT; fi
fi
exit "$result"

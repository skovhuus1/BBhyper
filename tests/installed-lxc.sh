#!/bin/bash

# Sourced by the installed management smoke test after first login and enrollment.
installed_lxc_submit() {
    local operation=$1 target=$2 state=$3 url=$4 payload=$5
    request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
        --data-binary "$payload" "$url" > "$temp/lxc-accepted" || return 1
    grep -Fq "\"id\":\"$operation\"" "$temp/lxc-accepted" || return 1
    wait_job "$operation" "$temp/lxc-job" || return 1
    grep -Fq "\"result\":{\"id\":\"$target\",\"state\":\"$state\"}" "$temp/lxc-job"
}

installed_lxc_operation() {
    local id=$1 action=$2 state=$3 payload=$4 operation
    operation=$(< /proc/sys/kernel/random/uuid)
    if ! installed_lxc_submit "$operation" "$id" "$state" "$origin/api/v1/hosts/$host/containers/$id/operations" \
        "$(printf '{"id":"%s","action":"%s"%s}' "$operation" "$action" "$payload")"; then
        journalctl --no-pager -u "bbhyper-container-job@$operation.service" -n 25 >&2
        installed_lxc_diagnostics "$id"
        return 1
    fi
}

installed_lxc_diagnostics() {
    local id=$1
    journalctl --no-pager -u "bbhyper-container@$id.service" -n 25 >&2
    tail -30 "/run/bbhyper-lxc-$id/start.log" >&2 || true
    journalctl -k --no-pager -g 'apparmor=.*DENIED|lxc-start' -n 20 >&2 || true
}

installed_lxc_guest() {
    local id=$1
    shift
    timeout 4 lxc-attach -P /var/lib/bbhyper-lxc -n "$id" -- /bin/busybox "$@"
}

installed_lxc_ready() {
    local id=$1 attempt
    for ((attempt=0; attempt<16; attempt++)); do
        if installed_lxc_guest "$id" test -f /run/bbhyper-ready 2>/dev/null; then return; fi
        sleep 1
    done
    installed_lxc_diagnostics "$id"
    return 1
}

installed_lxc_inventory() {
    local id=$1 state=$2 attempt
    for ((attempt=0; attempt<60; attempt++)); do
        request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/lxc-inventory"
        if python3 - "$temp/lxc-inventory" "$id" "$state" <<'PY'
import json
import sys

path, identifier, expected = sys.argv[1:]
with open(path) as source:
    resources = json.load(source)["resources"]
items = [item for item in resources if item["kind"] == "container" and item["externalId"] == f"bbhyper/{identifier}"]
if expected == "removed":
    sys.exit(bool(items))
sys.exit(not any(item["status"] == expected and not item.get("stale") for item in items))
PY
        then return; fi
        sleep 1
    done
    printf 'Container %s did not reach inventory state %s.\n' "$id" "$state" >&2
    return 1
}

test_installed_lxc() {
    local root=/var/lib/bbhyper-lxc media=/var/lib/bbhyper/container-templates
    local url="$origin/api/v1/hosts/$host/containers"
    local source clone privileged source_uid source_gid clone_uid clone_gid attempt
    source=$(< /proc/sys/kernel/random/uuid)
    clone=$(< /proc/sys/kernel/random/uuid)
    privileged=$(< /proc/sys/kernel/random/uuid)

    test -d "$root"
    test -d "$media"
    if [[ -r /sys/module/apparmor/parameters/enabled ]] &&
        [[ $(< /sys/module/apparmor/parameters/enabled) == Y ]]; then
        systemctl is-active --quiet apparmor.service
        grep -Eq '^lxc-container-default(-cgns)? \(enforce\)$' /sys/kernel/security/apparmor/profiles
    fi
    mkdir -p "$temp/lxc-root"/{bin,sbin,etc,dev,proc,sys,run,var}
    install -m 0755 /usr/lib/bbhyper/bbh-ci-lxc-busybox "$temp/lxc-root/bin/busybox"
    ln -s /bin/busybox "$temp/lxc-root/sbin/init"
    cat > "$temp/lxc-root/etc/inittab" <<'INIT'
::sysinit:/bin/busybox touch /run/bbhyper-ready
::shutdown:/bin/busybox true
INIT
    tar --numeric-owner --owner=0 --group=0 -C "$temp/lxc-root" -czf "$media/ci-lxc.tar.gz" .
    for ((attempt=0; attempt<60; attempt++)); do
        request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/lxc-inventory"
        if grep -Fq '"containerTemplates":["ci-lxc"]' "$temp/lxc-inventory"; then break; fi
        sleep 1
    done
    grep -Fq '"containerManagement":true' "$temp/lxc-inventory"
    grep -Fq '"containerTemplates":["ci-lxc"]' "$temp/lxc-inventory"

    installed_lxc_submit "$source" "$source" stopped "$url" \
        "$(printf '{"id":"%s","action":"create","name":"CI LXC source","template":"ci-lxc"}' "$source")"
    installed_lxc_operation "$source" start running ''
    installed_lxc_ready "$source"
    installed_lxc_inventory "$source" running
    installed_lxc_guest "$source" sh -c 'test ! -e /var/lib/bbhyper-lxc && echo source-data > /var/fixture'
    source_uid=$(installed_lxc_guest "$source" awk '$1 == 0 {print $2}' /proc/self/uid_map)
    source_gid=$(installed_lxc_guest "$source" awk '$1 == 0 {print $2}' /proc/self/gid_map)
    test "$source_uid" -gt 0
    test "$source_gid" -gt 0
    test "$(stat -c '%u:%g' "$root/$source/rootfs/var/fixture")" = "$source_uid:$source_gid"
    installed_lxc_operation "$source" freeze suspended ''
    test "$(lxc-info -P "$root" -n "$source" -sH)" = FROZEN
    installed_lxc_operation "$source" thaw running ''
    test "$(lxc-info -P "$root" -n "$source" -sH)" = RUNNING
    installed_lxc_operation "$source" stop stopped ''

    installed_lxc_submit "$clone" "$clone" stopped "$url" \
        "$(printf '{"id":"%s","action":"clone","source":"%s","name":"CI LXC clone"}' "$clone" "$source")"
    installed_lxc_operation "$clone" start running ''
    installed_lxc_ready "$clone"
    test "$(installed_lxc_guest "$clone" cat /var/fixture)" = source-data
    clone_uid=$(installed_lxc_guest "$clone" awk '$1 == 0 {print $2}' /proc/self/uid_map)
    clone_gid=$(installed_lxc_guest "$clone" awk '$1 == 0 {print $2}' /proc/self/gid_map)
    test "$clone_uid" -gt 0
    test "$clone_gid" -gt 0
    test "$clone_uid" != "$source_uid"
    test "$clone_gid" != "$source_gid"
    if setpriv --reuid="$clone_uid" --regid="$clone_gid" --clear-groups test -x "$root/$source"; then
        printf 'The clone identity could enter the source container directory.\n' >&2
        return 1
    fi
    installed_lxc_guest "$clone" sh -c 'echo clone-data > /var/fixture'
    test "$(cat "$root/$source/rootfs/var/fixture")" = source-data
    installed_lxc_operation "$clone" stop stopped ''

    test "$(request --no-fail -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" \
        -H 'Content-Type: application/json' -o "$temp/lxc-rejected" -w '%{http_code}' \
        --data-binary "$(printf '{"id":"%s","action":"create","name":"CI LXC privileged","template":"ci-lxc","privileged":true}' "$privileged")" \
        "$url")" = 400
    grep -Fq '"code":"invalid_container"' "$temp/lxc-rejected"
    test ! -e "$root/$privileged"
    installed_lxc_submit "$privileged" "$privileged" stopped "$url" \
        "$(printf '{"id":"%s","action":"create","name":"CI LXC privileged","template":"ci-lxc","privileged":true,"confirmed":true}' "$privileged")"
    installed_lxc_operation "$privileged" start running ''
    installed_lxc_ready "$privileged"
    test "$(installed_lxc_guest "$privileged" awk '$1 == 0 {print $2}' /proc/self/uid_map)" = 0
    installed_lxc_guest "$privileged" test ! -e "$root"
    installed_lxc_operation "$privileged" stop stopped ''

    installed_lxc_operation "$clone" delete removed ',"name":"CI LXC clone","confirmed":true'
    installed_lxc_operation "$source" delete removed ',"name":"CI LXC source","confirmed":true'
    installed_lxc_operation "$privileged" delete removed ',"name":"CI LXC privileged","confirmed":true'
    installed_lxc_inventory "$source" removed
    installed_lxc_inventory "$clone" removed
    installed_lxc_inventory "$privileged" removed
    test ! -e "$root/$source"
    test ! -e "$root/$clone"
    test ! -e "$root/$privileged"
    test -s "$media/ci-lxc.tar.gz"
    printf '\nBBHYPER_INSTALLED_LXC_OK\n'
}

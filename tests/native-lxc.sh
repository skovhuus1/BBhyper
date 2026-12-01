#!/bin/bash
set -euo pipefail

compute=${1:?provide the Linux bbhyper-compute binary}
unit=${2:?provide the installed systemd unit template}
probe=${3:-}
job_unit=${4:-}
if [[ ${BBHYPER_TEST_LXC_DISPOSABLE:-} != 1 || $EUID != 0 || -e /var/lib/bbhyper-lxc ]]; then
    echo "Use a clean disposable Debian system with LXC, systemd and busybox-static." >&2
    exit 1
fi

install -D -m 0755 "$compute" /usr/lib/bbhyper/bbhyper-compute
install -D -m 0644 "$unit" /etc/systemd/system/bbhyper-container@.service
if [[ -n $job_unit ]]; then
    test -n "$probe"
    install -D -m 0644 "$job_unit" /etc/systemd/system/bbhyper-container-job@.service
fi
systemctl daemon-reload
compute=/usr/lib/bbhyper/bbhyper-compute
root=/var/lib/bbhyper-lxc
media=/var/lib/bbhyper/container-templates
temp=$(mktemp -d)
trap 'rm -rf -- "$temp"' EXIT

"$compute" container prepare
"$compute" container prepare
mkdir -p "$temp/rootfs"/{bin,sbin,etc,dev,proc,sys,run,var}
install -m 0755 /usr/bin/busybox "$temp/rootfs/bin/busybox"
ln -s /bin/busybox "$temp/rootfs/sbin/init"
cat > "$temp/rootfs/etc/inittab" <<'EOF'
::sysinit:/bin/busybox touch /run/bbhyper-ready
::shutdown:/bin/busybox true
EOF
tar --numeric-owner --owner=0 --group=0 -C "$temp/rootfs" -czf "$media/local-test.tar.gz" .
test "$("$compute" container templates)" = '["local-test"]'
source_id=$(< /proc/sys/kernel/random/uuid)
clone_id=$(< /proc/sys/kernel/random/uuid)
privileged_id=$(< /proc/sys/kernel/random/uuid)
rename_id=$(< /proc/sys/kernel/random/uuid)
old_freeze=$(< /proc/sys/kernel/random/uuid)

guest() {
    local id=$1
    shift
    lxc-attach -P "$root" -n "$id" -- /bin/busybox "$@"
}
ready() {
    local id=$1 attempt
    for ((attempt=0; attempt<12; ++attempt)); do
        if guest "$id" test -f /run/bbhyper-ready 2>/dev/null; then return; fi
        sleep 1
    done
    return 1
}
diagnostics() {
    local result=$? id log
    if ((result != 0)); then
        journalctl -u "bbhyper-container@$source_id.service" -u "bbhyper-container@$clone_id.service" \
            -u "bbhyper-container@$privileged_id.service" --no-pager -n 50 >&2
        journalctl -k -g 'apparmor=.*DENIED|lxc-start' --no-pager -n 20 >&2 || true
        for id in "$source_id" "$clone_id" "$privileged_id"; do
            log="/run/bbhyper-lxc-$id/start.log"
            if [[ -f $log ]]; then tail -n 35 -- "$log" >&2; fi
        done
    fi
}
trap diagnostics ERR

"$compute" container create --id "$source_id" --name "LXC source" --template local-test
"$compute" container create --id "$source_id" --name "LXC source" --template local-test
if "$compute" container create --id "$source_id" --name "Other name" --template local-test; then exit 1; fi
if "$compute" container freeze --id "$source_id" --operation-id "$old_freeze"; then exit 1; fi
"$compute" container start --id "$source_id"
ready "$source_id"
if "$compute" container freeze --id "$source_id" --operation-id "$old_freeze"; then exit 1; fi
test "$(lxc-info -P "$root" -n "$source_id" -sH)" = RUNNING
test "$(guest "$source_id" id -u)" = 0
guest "$source_id" sh -c 'test ! -e /var/lib/bbhyper-lxc && printf "persistent fixture\n" > /var/fixture'
source_map=$(guest "$source_id" awk '$1 == 0 {print $2}' /proc/self/uid_map)
test "$source_map" -gt 0
test "$source_map" = "$(stat -c '%u' "$root/$source_id/rootfs/var/fixture")"
if [[ -n $probe ]]; then
    install -m 0755 "$probe" /usr/lib/bbhyper/bbhyper-lxc-inventory.test
    install -d -m 0755 /run/lxc/lock
    mkdir -p "/var/lib/lxc/$source_id"
    printf 'lxc.uts.name = external-lxc-fixture\n' > "/var/lib/lxc/$source_id/config"
    systemd-run --wait --collect --pipe --property=ProtectSystem=strict --property=NoNewPrivileges=yes \
        --property=ReadWritePaths=/run/lxc/lock --property=ProtectControlGroups=yes \
        --setenv=BBHYPER_TEST_MANAGED_LXC="$source_id" /usr/lib/bbhyper/bbhyper-lxc-inventory.test \
        -test.v -test.run '^TestManagedLXCInventoryOnLinux$'
fi

if "$compute" container clone --id "$rename_id" --source "$source_id" --name "Running source"; then exit 1; fi
if "$compute" container delete --id "$source_id" --name "LXC source" --confirm; then exit 1; fi
"$compute" container freeze --id "$source_id"
test "$(lxc-info -P "$root" -n "$source_id" -sH)" = FROZEN
"$compute" container thaw --id "$source_id"
test "$(lxc-info -P "$root" -n "$source_id" -sH)" = RUNNING
"$compute" container stop --id "$source_id"
"$compute" container clone --id "$clone_id" --source "$source_id" --name "LXC clone"
cmp "$root/$source_id/rootfs/var/fixture" "$root/$clone_id/rootfs/var/fixture"
clone_map=$(stat -c '%u' "$root/$clone_id/rootfs/var/fixture")
test "$source_map" != "$clone_map"
if setpriv --reuid="$clone_map" --regid="$clone_map" --clear-groups test -x "$root/$source_id"; then exit 1; fi
"$compute" container start --id "$source_id"
"$compute" container start --id "$clone_id"
ready "$source_id"
ready "$clone_id"
test "$(guest "$clone_id" cat /var/fixture)" = "persistent fixture"
guest "$clone_id" sh -c 'echo changed > /var/fixture'
test "$(guest "$source_id" cat /var/fixture)" = "persistent fixture"
"$compute" container stop --id "$source_id"
"$compute" container stop --id "$clone_id"

if "$compute" container create --id "$privileged_id" --name "LXC privileged" --template local-test --privileged; then exit 1; fi
"$compute" container create --id "$privileged_id" --name "LXC privileged" --template local-test --privileged --confirm
"$compute" container start --id "$privileged_id"
ready "$privileged_id"
test "$(guest "$privileged_id" awk '$1 == 0 {print $2}' /proc/self/uid_map)" = 0
guest "$privileged_id" sh -c 'test ! -e /var/lib/bbhyper-lxc'
"$compute" container stop --id "$privileged_id"

if "$compute" container delete --id "$clone_id" --name "Wrong name" --confirm; then exit 1; fi
mkdir -p "$temp/keep" "$root/$clone_id/rootfs/mounted"
printf 'outside the container\n' > "$temp/keep/sentinel"
mount --bind "$temp/keep" "$root/$clone_id/rootfs/mounted"
if "$compute" container delete --id "$clone_id" --name "LXC clone" --confirm; then exit 1; fi
umount "$root/$clone_id/rootfs/mounted"
test "$(cat "$temp/keep/sentinel")" = "outside the container"
delete_id=$(< /proc/sys/kernel/random/uuid)
"$compute" container delete --id "$clone_id" --operation-id "$delete_id" --name "LXC clone" --confirm
"$compute" container delete --id "$clone_id" --operation-id "$delete_id" --name "LXC clone" --confirm
test ! -e "$root/$clone_id"
test -f "$root/$source_id/rootfs/var/fixture"
test -f "$media/local-test.tar.gz"
"$compute" container delete --id "$source_id" --name "LXC source" --confirm
"$compute" container delete --id "$privileged_id" --name "LXC privileged" --confirm
test "$("$compute" container list)" = '[]'
if [[ -n $probe ]]; then test -f "/var/lib/lxc/$source_id/config"; fi
if [[ -n $job_unit ]]; then
    systemd-run --wait --collect --pipe --property=ProtectSystem=strict --property=NoNewPrivileges=yes \
        --property=ReadWritePaths="/run/lxc/lock /var/lib/bbhyper/lxc-jobs" --property=ProtectControlGroups=yes \
        --setenv=BBHYPER_TEST_CONTAINER_JOBS=1 /usr/lib/bbhyper/bbhyper-lxc-inventory.test \
        -test.v -test.run '^TestContainerJobsOnLinux$'
    test "$("$compute" container list)" = '[]'
    echo BBHYPER_NATIVE_LXC_JOBS_OK
fi
echo BBHYPER_NATIVE_LXC_OK

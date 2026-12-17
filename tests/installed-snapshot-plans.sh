#!/bin/bash
# Sourced by installed-guest-filesystem.sh. It provides vm, disk, unit and qga.

origin=https://127.0.0.1
api="$origin/api/v1"
cookiejar="$work/management-session"
browser=false
if [[ -f /usr/lib/bbhyper/bbh-ci-snapshot-browser-port ]]; then
    browser=true
    port=$(< /usr/lib/bbhyper/bbh-ci-snapshot-browser-port)
    [[ $port =~ ^[0-9]{1,5}$ ]] || return 1
    ((port > 1023 && port <= 65535)) || return 1
    origin="$origin:$port"
    interface=$(ip -o link | awk -F ': ' '/52:54:00:bb:06:61/ {print $2}')
    test -n "$interface"
    ip link set "$interface" up
    ip address replace 10.0.2.15/24 dev "$interface"
    systemctl stop bbh-refresh-management.timer bbh-refresh-management.service
    printf 'BBHYPER_PUBLIC_ORIGIN=%s\n' "$origin" > /etc/bbhyper/manager.env
    printf 'listen 127.0.0.1:443 ssl;\nlisten 10.0.2.15:443 ssl;\n' > /etc/bbhyper/listener.conf
    # The disposable browser fixture serves both its private address and loopback.
    openssl req -new -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 \
        -sha256 -nodes -days 1 -subj '/CN=127.0.0.1' -addext 'subjectAltName=IP:127.0.0.1,IP:10.0.2.15' \
        -keyout "$work/snapshot-web.key" -out "$work/snapshot-web.crt" >/dev/null 2>&1
    install -m 0600 "$work/snapshot-web.key" /var/lib/bbhyper/credentials/tls.key
    install -m 0644 "$work/snapshot-web.crt" /var/lib/bbhyper/credentials/tls.crt
    systemctl restart bbh-manager.service bbh-web.service
fi

http() {
    curl --silent --show-error --fail-with-body --max-time 15 \
        --cacert /var/lib/bbhyper/credentials/tls.crt "$@"
}

for ((attempt=0; attempt<45; attempt++)); do
    if http "$api/session" > "$work/anonymous" 2>/dev/null; then
        break
    fi
    sleep 1
done
if ! grep -Fq '"setupRequired":true' "$work/anonymous"; then
    http -i "$api/session" || true
    journalctl -u bbh-web.service --no-pager -n 12 || true
    return 1
fi
python3 - /usr/lib/bbhyper/bbh-ci-login > "$work/setup" <<'PYTHON'
import json
import pathlib
import sys

password = pathlib.Path(sys.argv[1]).read_text().removesuffix("\n")
assert len(password) == 8
print(json.dumps({"username": "bbhyper-ci", "password": password}))
PYTHON
if ! http -c "$cookiejar" -H "Origin: $origin" -H 'Content-Type: application/json' \
    --data-binary "@$work/setup" "$api/setup" > "$work/setup-result"; then
    cat "$work/setup-result" >&2
    return 1
fi
rm -- "$work/setup"
csrf=$(http -b "$cookiejar" "$api/session" | python3 -c \
    'import json,sys; print(json.load(sys.stdin)["csrfToken"])')
test -n "$csrf"

management() {
    local response="$work/management-response"
    if http -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' "$@" > "$response"; then
        cat "$response"
    else
        printf 'Management API request failed for %s.\n' "${@: -1}" >&2
        cat "$response" >&2
        return 1
    fi
}

host=$(management "$api/inventory" | python3 -c \
    'import json,sys; print(next(host["id"] for host in json.load(sys.stdin)["hosts"] if host["endpoint"] == "https://127.0.0.1:9450"))')
test "${#host}" -eq 36
host_api="$api/hosts/$host"
management -X POST "$host_api/refresh"
management "$host_api/snapshot-sources" | python3 -c \
    'import json,sys; assert any(vm["id"] == sys.argv[1] for vm in json.load(sys.stdin))' "$vm"

plan_url="$host_api/snapshot-plans"
if $browser; then
    for ((attempt=0; attempt<70; attempt++)); do
        management "$plan_url" | python3 -c '
import json, sys
plan = next((p for p in json.load(sys.stdin) if p["vmId"] == sys.argv[1]), None)
if plan is not None:
    print(json.dumps(plan))
' "$vm" > "$work/created-plan"
        if [[ -s $work/created-plan ]]; then
            break
        fi
        sleep 1
    done
else
    management -X PUT --data-binary '{"enabled":true,"cron":"* * * * *","keep":2}' \
        "$plan_url/$vm" > "$work/created-plan"
fi
plan=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])' < "$work/created-plan")
test "${#plan}" -eq 36

read_plan() {
    management "$plan_url" | python3 -c \
        'import json,sys; print(json.dumps(next(plan for plan in json.load(sys.stdin) if plan["id"]==sys.argv[1])))' "$plan"
}

wait_scheduled_snapshot() {
    local prior=$1 output=$2
    for ((attempt=0; attempt<95; attempt++)); do
        read_plan > "$output"
        python3 - "$output" "$prior" <<'PYTHON' && return 0
import json
import sys

with open(sys.argv[1]) as source:
    record = json.load(source)
if record.get("lastJobId") == sys.argv[2] or not record.get("lastJobId"):
    sys.exit(1)
if record.get("lastRunStatus") in ("failed", "recovery_required"):
    sys.exit(2)
sys.exit(record.get("lastRunStatus") != "completed")
PYTHON
        if [[ $? == 2 ]]; then
            break
        fi
        sleep 1
    done
    cat "$output" >&2
    return 1
}

wait_job() {
    local id=$1 output=$2
    for ((attempt=0; attempt<65; attempt++)); do
        management "$api/jobs/$id" > "$output"
        if grep -Fq '"status":"completed"' "$output"; then
            return 0
        fi
        if grep -Eq '"status":"(failed|recovery_required)"' "$output"; then
            break
        fi
        sleep 1
    done
    cat "$output" >&2
    return 1
}

previous=
prior_plan="$work/created-plan"
for generation in 1 2 3; do
    current_plan="$work/plan-$generation"
    wait_scheduled_snapshot "$previous" "$current_plan"
    previous=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["lastJobId"])' < "$current_plan")
    printf '%s\n' "$previous" > "$work/generation-$generation"
    management "$api/jobs/$previous" > "$work/scheduled-job"
    python3 - "$prior_plan" "$current_plan" "$work/scheduled-job" "$plan" "$vm" <<'PYTHON'
from datetime import datetime, timedelta
import json
import pathlib
import sys

previous, current, job = (json.loads(pathlib.Path(path).read_text()) for path in sys.argv[1:4])
due = datetime.fromisoformat(previous["nextRunAt"])
following = datetime.fromisoformat(current["nextRunAt"])
started = datetime.fromisoformat(job["createdAt"])
assert following == due + timedelta(minutes=1), (due, following)
assert due <= started < following, (started, due, following)
assert current["lastSnapshotAt"] and job["kind"] == "vm.filesystem.snapshot"
assert job["status"] == "completed" and job["id"] == current["lastJobId"]
assert job["request"]["planId"] == sys.argv[4] and job["request"]["vmId"] == sys.argv[5]
assert job["request"]["keep"] == 2 and job["result"]["snapshot"] == "bbh-" + job["id"]
PYTHON
    prior_plan="$current_plan"
    printf 'Confirmed schedule interval %s.\n' "$generation"
    case "$generation" in
        1) qga middle ;;
        2) qga change ;;
    esac
done
echo BBHYPER_INSTALLED_SNAPSHOT_PLAN_INTERVALS_OK

expired=$(< "$work/generation-1")
selected=$(< "$work/generation-2")
latest=$(< "$work/generation-3")
python3 - "$prior_plan" > "$work/pause-plan" <<'PYTHON'
import json
import sys

with open(sys.argv[1]) as source:
    current = json.load(source)
print(json.dumps({"revision": current["revision"], "enabled": False, "cron": current["cron"], "keep": current["keep"]}))
PYTHON
management -X PUT --data-binary "@$work/pause-plan" "$plan_url/$vm" > "$work/paused"
grep -Fq '"enabled":false' "$work/paused"

stop=$(< /proc/sys/kernel/random/uuid)
management -X POST --data-binary "{\"id\":\"$stop\",\"action\":\"shutdown\",\"confirmed\":true}" \
    "$host_api/vms/$vm/power" > "$work/stop-accepted"
wait_job "$stop" "$work/stop-job"
test "$(systemctl show --property=ActiveState --value "$unit")" = inactive
management -X POST "$host_api/refresh"
if ! management "$plan_url/$vm/generations" > "$work/retained"; then
    python3 - "$disk" <<'PYTHON' >&2 || true
import os
import struct
import sys

with open(sys.argv[1], "rb") as disk:
    header = disk.read(104)
    version = struct.unpack_from(">I", header, 4)[0]
    capacity = struct.unpack_from(">Q", header, 24)[0]
    count, offset = struct.unpack_from(">IQ", header, 60)
    features = struct.unpack_from(">Q", header, 72)[0] if version == 3 else 0
    print(f"QCOW2 file size={os.fstat(disk.fileno()).st_size} version={version} capacity={capacity} "
          f"features={features:#x} snapshots={count} table={offset}")
    for _ in range(min(count, 5)):
        offset = (offset + 7) & ~7
        disk.seek(offset)
        entry = disk.read(40)
        id_size, name_size = struct.unpack_from(">HH", entry, 12)
        extra_size = struct.unpack_from(">I", entry, 36)[0]
        end = offset + 40 + extra_size + id_size + name_size
        print(f"QCOW2 snapshot entry offset={offset} id_size={id_size} name_size={name_size} "
              f"extra_size={extra_size} end={end}")
        offset = end
PYTHON
    qemu-img info --output=json -f qcow2 "$disk" >&2 || true
    return 1
fi
revision=$(python3 -c '
import json, sys
catalog = json.load(sys.stdin)
assert catalog["sourceState"] == "stopped" and catalog["restoreCapable"], catalog
assert [entry["id"] for entry in catalog["generations"]] == [sys.argv[2], sys.argv[1]], catalog
print(catalog["sourceRevision"])
' "$selected" "$latest" < "$work/retained")
test "${#revision}" -eq 64
qemu-img info --output=json -f qcow2 "$disk" | python3 -c \
    'import json,sys; assert {item["name"] for item in json.load(sys.stdin)["snapshots"]} == {"bbh-"+id for id in sys.argv[1:]}' \
    "$selected" "$latest"
state_dir="/etc/bbhyper/vms/.guest-filesystems/$vm"
test ! -e "$state_dir/snapshot-state-$expired"
test -f "$state_dir/snapshot-state-$selected/tpm/tpm2-00.permall"
test -f "$state_dir/snapshot-state-$latest/efi-vars.fd"
echo BBHYPER_INSTALLED_SNAPSHOT_PLAN_RETENTION_OK

restore_name='Recovered scheduled generation'
restore_url="$host_api/snapshot-generations/$selected/restores"
source_sha=$(sha256sum "$disk")
if $browser; then
    for ((attempt=0; attempt<75; attempt++)); do
        management "$restore_url" | python3 -c '
import json, sys
jobs = [job for job in json.load(sys.stdin) if job.get("request", {}).get("name") == sys.argv[1]]
assert len(jobs) <= 1, jobs
if jobs:
    print(json.dumps(jobs[0]))
' "$restore_name" > "$work/restore-accepted"
        if [[ -s $work/restore-accepted ]]; then
            break
        fi
        sleep 1
    done
    restore_id=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])' < "$work/restore-accepted")
else
    restore_id=$(< /proc/sys/kernel/random/uuid)
fi
printf '{"id":"%s","sourceRevision":"%s","name":"%s"}' "$restore_id" "$revision" "$restore_name" > "$work/restore-request"
if ! $browser; then
    management -X POST --data-binary "@$work/restore-request" "$restore_url" > "$work/restore-accepted"
fi
wait_job "$restore_id" "$work/restore-complete"
management -X POST --data-binary "@$work/restore-request" "$restore_url" > "$work/restore-replayed"
management "$restore_url" > "$work/restore-history"
python3 - "$work" "$restore_id" "$selected" "$vm" <<'PYTHON'
import json
import pathlib
import sys

work = pathlib.Path(sys.argv[1])
accepted, completed, replayed, history = (
    json.loads((work / name).read_text())
    for name in ("restore-accepted", "restore-complete", "restore-replayed", "restore-history")
)
assert accepted["id"] == completed["id"] == replayed["id"] == sys.argv[2]
assert completed["kind"] == "vm.filesystem.restore" and completed["status"] == "completed"
assert completed["result"]["generationId"] == sys.argv[3] and completed["result"]["sourceVmId"] == sys.argv[4]
assert completed["result"]["virtualBytes"] == 1024**3
assert [item["id"] for item in history] == [sys.argv[2]]
PYTHON

restored="/var/lib/private/bbhyper-guest-$restore_id"
restored_unit="bbhyper-vm@$restore_id.service"
test "$(systemctl show --property=ActiveState --value "$restored_unit")" = inactive
test "$(sha256sum "$disk")" = "$source_sha"
qemu-img convert -f qcow2 -O raw "$restored/disk.qcow2" "$work/scheduled-restored.raw"
test "$(debugfs -R 'cat /proof' "$work/scheduled-restored.raw" 2>/dev/null)" = 'middle snapshot'
for component in efi-vars.fd tpm/tpm2-00.permall; do
    cmp "$state_dir/snapshot-state-$selected/$component" "$restored/$component"
done
python3 - "/etc/bbhyper/vms/$restore_id.json" "$iso" "$digest" <<'PYTHON'
import json
import pathlib
import sys

path = pathlib.Path(sys.argv[1])
definition = json.loads(path.read_text())
assert definition["guestFirmware"] == {"mode": "uefi", "tpm2": True}
assert definition["vcpus"] == 1 and definition["memoryMiB"] == 384 and definition["guestAgentEnabled"]
assert not definition.get("networkVlan") and not definition.get("iso")
# The disposable ext4 test disk needs its guest test kernel from this fixture ISO.
definition.update(iso=sys.argv[2], isoSha256=sys.argv[3])
path.write_text(json.dumps(definition))
PYTHON
install -d -m 0755 "/etc/systemd/system/$restored_unit.d"
install -m 0644 "/etc/systemd/system/$unit.d/90-fixture-tcg.conf" "/etc/systemd/system/$restored_unit.d/"
systemctl daemon-reload
"$compute" start "$restore_id"
qga verify-middle "$restore_id"
qga write "$restore_id"
# Exercise the second destination on the disposable source. Keep every
# retained generation, the VM identity, firmware and the original networks.
replace_id=$(< /proc/sys/kernel/random/uuid)
cp "/etc/bbhyper/vms/$vm.json" "$work/before-in-place.json"
python3 - "$work/before-in-place.json" "$vm" "$replace_id" "$revision" > "$work/replace-request" <<'PYTHON'
import json, sys
vm = json.load(open(sys.argv[1]))
name = vm["name"].strip()
print(json.dumps(dict(id=sys.argv[3],sourceRevision=sys.argv[4],name=name,confirmName=name,replaceVmId=sys.argv[2])))
PYTHON
management -X POST --data-binary "@$work/replace-request" "$restore_url" > "$work/replace-accepted"
wait_job "$replace_id" "$work/replace-complete"
management -X POST --data-binary "@$work/replace-request" "$restore_url" > "$work/replace-replayed"
python3 - "$work" "$vm" "$replace_id" <<'PYTHON'
import json, pathlib, sys
work = pathlib.Path(sys.argv[1])
before = json.loads((work / "before-in-place.json").read_text())
after = json.loads(pathlib.Path("/etc/bbhyper/vms/"+sys.argv[2]+".json").read_text())
for field in ("id","name","networkVlan","additionalNetworkAdapters","guestFirmware","vcpus","memoryMiB","startPolicy","iso"):
    assert before.get(field) == after.get(field), field
for f in ("replace-complete","replace-replayed"):
    job = json.loads((work/f).read_text())
    assert job["id"] == job["request"]["replaceOperationId"] == sys.argv[3]
    assert job["status"] == "completed" and job["result"]["vmId"] == sys.argv[2]
PYTHON
test "$(systemctl show --property=ActiveState --value "$unit")" = inactive
qemu-img info --output=json -f qcow2 "$disk" | python3 -c \
    'import json,sys; assert {s["name"] for s in json.load(sys.stdin)["snapshots"]} == {"bbh-"+i for i in sys.argv[1:]}' "$selected" "$latest"
qemu-img convert -f qcow2 -O raw "$disk" "$work/in-place.raw"
test "$(debugfs -R 'cat /proof' "$work/in-place.raw" 2>/dev/null)" = 'middle snapshot'
for component in efi-vars.fd tpm/tpm2-00.permall; do
    cmp "$state_dir/snapshot-state-$selected/$component" "$(dirname "$disk")/$component"
done
echo BBHYPER_INSTALLED_SNAPSHOT_IN_PLACE_OK
echo BBHYPER_INSTALLED_SNAPSHOT_PLAN_RESTORE_OK

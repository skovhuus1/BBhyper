#!/bin/bash
set -Eeuo pipefail
umask 077

compute=/usr/lib/bbhyper/bbhyper-compute
work=$(mktemp -d)
vm=
finish() {
    local status=$?
    if ((status != 0)); then
        if [[ -n $vm ]]; then
            journalctl --boot --no-pager -n 45 -u 'bbhyper-vm@*.service' -u 'bbhyper-guest-filesystem@*.service' \
                -u 'bbhyper-snapshot-restore@*.service' -u bbh-agent.service -u bbh-manager.service || true
        fi
        echo BBHYPER_INSTALLED_FILESYSTEM_FAILED
    fi
    rm -rf -- "$work"
}
trap finish EXIT
trap 'printf "Installed filesystem snapshot failed in %s at line %d (exit %d).\n" "${BASH_SOURCE[0]}" "$LINENO" "$?" >&2' ERR

agent=https://127.0.0.1:9450
agent_state=/etc/bbhyper-agent
controller=/var/lib/bbhyper/credentials/controller
agent_id=$(<"$agent_state/agent-id")
agent_token=$(<"$agent_state/token")
agent_request() {
    curl --silent --show-error --max-time 12 \
        --cacert "$agent_state/tls.crt" --cert "$controller/tls.crt" --key "$controller/tls.key" \
        -H "Authorization: Bearer $agent_token" -H "X-BBHyper-Agent-ID: $agent_id" "$@"
}
for ((waited=0; waited<50; waited++)); do
    if agent_request "$agent/v1/inventory" > "$work/inventory" 2>/dev/null &&
        grep -Fq '"vmFilesystemSnapshots":true' "$work/inventory"; then
        break
    fi
    sleep 0.4
done
grep -Fq '"vmFilesystemSnapshots":true' "$work/inventory"

media=/var/lib/bbhyper/content/iso
iso=bbh-ci-filesystem-guest.iso
install -m 0644 "/usr/lib/bbhyper/$iso" "$media/$iso"
digest=$(sha256sum "$media/$iso")
digest=${digest%% *}
"$compute" define --name 'Filesystem snapshot fixture' --vcpus 1 --ram 384 --disk 1 \
    --iso "$iso" --iso-sha256 "$digest" --guest-agent > "$work/definition.json"
vm=$(python3 -c 'import json,sys,uuid; machine=json.load(sys.stdin); assert machine["guestAgentEnabled"]; print(uuid.UUID(machine["id"]))' \
    < "$work/definition.json")
firmware=false
if [[ -f /usr/lib/bbhyper/bbh-ci-filesystem-firmware ]]; then
    firmware=true
fi
python3 - "/etc/bbhyper/vms/$vm.json" "$firmware" <<'PYTHON'
import json
import pathlib
import sys

path = pathlib.Path(sys.argv[1])
definition = json.loads(path.read_text())
definition["version"] = 5
definition["dataDiskController"] = True
definition["additionalNetworkAdapters"] = [
    {"slot": 1, "vlan": 0, "model": "e1000"},
    {"slot": 3, "vlan": 0, "model": "virtio-net-pci"},
]
if sys.argv[2] == "true":
    definition["guestFirmware"] = {"mode": "uefi", "tpm2": True}
path.write_text(json.dumps(definition))
PYTHON
unit="bbhyper-vm@$vm.service"
disk="/var/lib/private/bbhyper-guest-$vm/disk.qcow2"
install -d -m 0700 /var/lib/private "${disk%/*}"
if $firmware; then
    install -m 0600 /usr/share/OVMF/OVMF_VARS_4M.fd "${disk%/*}/efi-vars.fd"
    install -d -m 0700 "${disk%/*}/tpm"
fi
truncate -s 1G "$work/data.raw"
mkfs.ext4 -q -F "$work/data.raw"
qemu-img convert -f raw -O qcow2 "$work/data.raw" "$disk"
chmod 0600 "$disk"

# Keep the nested fixture independent of whether the test host exposes KVM.
install -d -m 0755 "/etc/systemd/system/$unit.d"
cat > "/etc/systemd/system/$unit.d/90-fixture-tcg.conf" <<'UNIT'
[Service]
InaccessiblePaths=-/dev/kvm
UNIT
systemctl daemon-reload
"$compute" start "$vm"

qga() {
    python3 - "/run/bbhyper-guest-${2:-$vm}/guest-agent.sock" "$1" <<'PYTHON'
import base64
import json
import socket
import sys
import time


def send(channel, command, arguments=None, delimiter=b""):
    request = {"execute": command}
    if arguments:
        request["arguments"] = arguments
    channel.write(delimiter + json.dumps(request).encode() + b"\n")
    channel.flush()


def receive(channel):
    return json.loads(channel.readline())["return"]


def open_agent(path):
    connection = socket.socket(socket.AF_UNIX)
    connection.settimeout(2)
    try:
        connection.connect(path)
        channel = connection.makefile("rwb")
        try:
            token = time.monotonic_ns()
            send(channel, "guest-sync-delimited", {"id": token}, b"\xff")
            while line := channel.readline():
                if b"\xff" in line and json.loads(line.rsplit(b"\xff", 1)[1]).get("return") == token:
                    return connection, channel
            raise RuntimeError("guest agent ended before synchronization")
        except BaseException:
            channel.close()
            raise
    except BaseException:
        connection.close()
        raise


for attempt in range(100):
    try:
        conn, stream = open_agent(sys.argv[1])
        break
    except (OSError, RuntimeError):
        if attempt == 99:
            raise
        time.sleep(0.25)
with conn, stream:
    send(stream, "guest-fsfreeze-status")
    assert receive(stream) == "thawed"
    action = sys.argv[2]
    if action != "ready":
        arguments = {"path": "/bin/write-test-filesystem", "capture-output": True}
        if action != "write":
            arguments.update(path="/bin/test-snapshot-firmware", arg=[action])
        send(stream, "guest-exec", arguments)
        pid = receive(stream)["pid"]
        for attempt in range(15):
            send(stream, "guest-exec-status", {"pid": pid})
            state = receive(stream)
            if state["exited"]:
                assert state["exitcode"] == 0, base64.b64decode(state.get("err-data", "")).decode()
                break
            time.sleep(0.15)
        else:
            raise RuntimeError("guest command did not finish")
    if action == "write":
        send(stream, "guest-shutdown", {"mode": "powerdown"})
PYTHON
}

qga ready
if $firmware; then
    qga initialize
fi
if [[ -f /usr/lib/bbhyper/bbh-ci-snapshot-plans ]]; then
    source /usr/lib/bbhyper/bbh-ci-snapshot-plans
    exit 0
fi
revision=$(agent_request "$agent/v1/inventory" | python3 -c \
    'import json,sys; print(next(r["configurationRevision"] for r in json.load(sys.stdin)["resources"] if r["externalId"] == sys.argv[1]))' "$vm")
test "${#revision}" -eq 64

snapshot_request() {
    local id=$1 plan=$2 keep=$3 expected=$4
    shift 4
    printf '{"vmId":"%s","planId":"%s","keep":%s,"revision":"%s"}' "$vm" "$plan" "$keep" "$expected" > "$work/snapshot-request.json"
    agent_request -X PUT -H 'Content-Type: application/json' --data-binary "@$work/snapshot-request.json" \
        "$@" "$agent/v1/filesystem-snapshot-jobs/$id"
}

wait_snapshot() {
    local id=$1 plan=$2 expected_revision=$3 expected_state=$4 state
    for ((attempt=0; attempt<80; attempt++)); do
        snapshot_request "$id" "$plan" 1 "$expected_revision" > "$work/snapshot-result.json"
        state=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["state"])' < "$work/snapshot-result.json")
        if [[ $state != pending ]]; then
            break
        fi
        sleep 0.25
    done
    test "$state" = "$expected_state"
    python3 - "$work/snapshot-result.json" "$id" "$vm" "$plan" "$expected_revision" "$state" <<'PYTHON'
import json
import sys

path, operation, vm, plan, revision, state = sys.argv[1:]
with open(path) as source:
    response = json.load(source)
if state == "completed":
    assert response["receipt"] == {
        "operationId": operation,
        "vmId": vm,
        "planId": plan,
        "revision": revision,
        "keep": 1,
        "snapshot": "bbh-" + operation,
    }
else:
    assert response["errorCode"] == "vm_revision_changed"
PYTHON
}

operation=$(< /proc/sys/kernel/random/uuid)
name=$("$compute" guest-filesystem-snapshot "$vm" "$operation")
test "$name" = "bbh-$operation"
test "$("$compute" guest-filesystem-snapshot "$vm" "$operation")" = "$name"
plan=$(< /proc/sys/kernel/random/uuid)
other_plan=$(< /proc/sys/kernel/random/uuid)
expired=$(< /proc/sys/kernel/random/uuid)
other=$(< /proc/sys/kernel/random/uuid)
retained=$(< /proc/sys/kernel/random/uuid)
wait_snapshot "$expired" "$plan" "$revision" completed
test "$("$compute" guest-filesystem-roll "$vm" "$other" "$other_plan" 1)" = "bbh-$other"
wait_snapshot "$retained" "$plan" "$revision" completed
wait_snapshot "$expired" "$plan" "$revision" completed
test "$(snapshot_request "$expired" "$plan" 2 "$revision" -o "$work/conflict.json" -w '%{http_code}')" = 409
grep -Fq '"code":"snapshot_rotation_conflict"' "$work/conflict.json"

verify_generations() {
    local state=$1 expected_revision=$2
    if ! agent_request --fail-with-body -X PUT -H 'Content-Type: application/json' \
        --data-binary "{\"vmId\":\"$vm\",\"planId\":\"$plan\"}" \
        "$agent/v1/filesystem-snapshot-catalog/$vm" > "$work/snapshot-catalog.json"; then
        printf 'Snapshot catalog failed for a %s VM.\n' "$state" >&2
        cat "$work/snapshot-catalog.json" >&2
        return 1
    fi
    python3 - "$work/snapshot-catalog.json" "$vm" "$plan" "$state" "$expected_revision" "$retained" <<'PYTHON'
import json
import sys

with open(sys.argv[1]) as source:
    catalog = json.load(source)
vm, plan, state, revision, retained = sys.argv[2:]
assert catalog == dict(vmId=vm, planId=plan, sourceState=state, sourceRevision=revision,
                       restoreCapable=True, generations=[retained]), catalog
PYTHON
}
verify_generations running "$revision"
"$compute" pause "$vm"
verify_generations paused "$revision"
"$compute" resume "$vm"
wrong_revision=$(printf '%064d' 0)
wait_snapshot "$(< /proc/sys/kernel/random/uuid)" "$plan" "$wrong_revision" failed
destination=$(< /proc/sys/kernel/random/uuid)
destination_name='Restored managed filesystem fixture'
if "$compute" guest-filesystem-restore-vm "$vm" "$revision" "$retained" "$destination" "$destination_name"; then
    echo 'Restore unexpectedly accepted a running source' >&2
    exit 1
fi
if $firmware; then
    qga change
fi
qga write
for ((waited=0; waited<80; waited++)); do
    if [[ $(systemctl show --property=ActiveState --value "$unit") == inactive ]]; then
        break
    fi
    sleep 0.25
done
test "$(systemctl show --property=ActiveState --value "$unit")" = inactive

# Simulate losing the outer job receipt after the capture and retention commit.
rm -- "/etc/bbhyper/vms/.snapshot-jobs/$retained/result.json"
python3 - "/etc/bbhyper/vms/$vm.json" <<'PYTHON'
import json
import pathlib
import sys

path = pathlib.Path(sys.argv[1])
definition = json.loads(path.read_text())
definition["name"] = "Edited after the confirmed snapshot"
definition["memoryMiB"] = 512
definition.pop("additionalNetworkAdapters")
definition["version"] = 1
path.write_text(json.dumps(definition))
PYTHON
systemctl restart bbh-agent.service
wait_snapshot "$retained" "$plan" "$revision" completed
wait_snapshot "$expired" "$plan" "$revision" completed
echo BBHYPER_INSTALLED_FILESYSTEM_AGENT_OK
qemu-img info --output=json -f qcow2 "$disk" | python3 -c \
    'import json,sys; assert {s["name"] for s in json.load(sys.stdin)["snapshots"]} == {"bbh-" + op for op in sys.argv[1:]}' \
    "$operation" "$other" "$retained"
echo BBHYPER_INSTALLED_FILESYSTEM_ROTATION_OK
qemu-img convert -f qcow2 -l "snapshot.name=$name" -O raw "$disk" "$work/snapshot.raw"
qemu-img convert -f qcow2 -O raw "$disk" "$work/active.raw"
test "$(debugfs -R 'cat /proof' "$work/snapshot.raw" 2>/dev/null)" = 'before snapshot'
test "$(debugfs -R 'cat /proof' "$work/active.raw" 2>/dev/null)" = 'after snapshot'
echo BBHYPER_INSTALLED_FILESYSTEM_SNAPSHOT_OK
"$compute" guest-filesystem-restore "$vm" "$retained" "$work/restored.qcow2" > "$work/restore.json"
qemu-img convert -f qcow2 -O raw "$work/restored.qcow2" "$work/restored.raw"
test "$(debugfs -R 'cat /proof' "$work/restored.raw" 2>/dev/null)" = 'before snapshot'
"$compute" import-vm --name 'Restored filesystem fixture' --format qcow2 --disk-bus virtio \
    --vcpus 1 --ram 384 --source "$work/restored.qcow2" > "$work/restored-vm.json"
python3 - "$work/restored-vm.json" "$vm" <<'PYTHON'
import json
import sys
import uuid

with open(sys.argv[1]) as source:
    restored = json.load(source)
assert uuid.UUID(restored["id"]) != uuid.UUID(sys.argv[2])
assert restored["importedDisk"]["virtualBytes"] == 1024**3
PYTHON
current_revision=$("$compute" definition-revision "$vm")
if [[ $(stat -c %u -- "$disk") -eq 0 ]]; then
    chown 65500:65500 -- "$disk"
fi
test "$(stat -c %u -- "$disk")" -ne 0
verify_generations stopped "$current_revision"
echo BBHYPER_INSTALLED_FILESYSTEM_CATALOG_OK
source_sha=$(sha256sum "$disk")
target_disk="/var/lib/private/bbhyper-guest-$destination/disk.qcow2"
target_definition="/etc/bbhyper/vms/$destination.json"
if "$compute" guest-filesystem-restore-vm "$vm" "$revision" "$retained" "$destination" "$destination_name" ||
    "$compute" guest-filesystem-restore-vm "$vm" "$current_revision" "$expired" "$destination" "$destination_name"; then
    echo 'Restore unexpectedly accepted a stale revision or expired generation' >&2
    exit 1
fi
test ! -e "$target_disk"
test ! -e "$target_definition"
restore_vm() {
    "$compute" guest-filesystem-restore-vm "$vm" "$current_revision" "$retained" "$destination" "$destination_name"
}
restore_vm > "$work/managed-restore.json"
test "$(systemctl show --property=ActiveState --value "bbhyper-vm@$destination.service")" = inactive
target_sha=$(sha256sum "$target_disk")
restore_vm > "$work/managed-replay.json"
cmp "$work/managed-restore.json" "$work/managed-replay.json"
if "$compute" guest-filesystem-restore-vm "$vm" "$current_revision" "$other" "$destination" "$destination_name"; then
    echo 'Restore unexpectedly reused the destination for a different generation' >&2
    exit 1
fi
# Reproduce a stop after disk publication and before the definition is saved.
mv -- "$target_definition" "$work/published-definition.json"
restore_vm > "$work/recovered-restore.json"
cmp "$work/managed-restore.json" "$work/recovered-restore.json"
test "$(sha256sum "$target_disk")" = "$target_sha"
qemu-img convert -f qcow2 -O raw "$target_disk" "$work/managed-restored.raw"
test "$(debugfs -R 'cat /proof' "$work/managed-restored.raw" 2>/dev/null)" = 'before snapshot'
test "$(sha256sum "$disk")" = "$source_sha"
python3 - "$work/managed-restore.json" "$destination" "$destination_name" <<'PYTHON'
import json
import sys

with open(sys.argv[1]) as source:
    restored = json.load(source)
assert restored["id"] == sys.argv[2] and restored["name"] == sys.argv[3]
assert restored["importedDisk"]["virtualBytes"] == 1024**3
assert restored["vcpus"] == 1 and restored["memoryMiB"] == 384 and restored["guestAgentEnabled"]
assert restored["dataDiskController"] is True
assert not restored.get("iso") and not restored.get("networkVlan")
assert restored["additionalNetworkAdapters"] == [
    {"slot": 1, "vlan": 0, "model": "e1000"},
    {"slot": 3, "vlan": 0, "model": "virtio-net-pci"},
], restored
PYTHON
echo BBHYPER_INSTALLED_FILESYSTEM_MANAGED_RESTORE_OK

agent_request "$agent/v1/inventory" > "$work/restore-inventory.json"
grep -Fq '"vmFilesystemSnapshotRestore":true' "$work/restore-inventory.json"
restore_id=$(< /proc/sys/kernel/random/uuid)
test "$(systemctl show --property=LoadState --value "bbhyper-snapshot-restore@$restore_id.service")" = loaded
restore_name='Snapshot via management fixture'
restore_payload() {
    python3 - "$vm" "$current_revision" "$1" "$restore_id" "$2" <<'PYTHON'
import json
import sys

print(json.dumps(dict(zip(("sourceVmId", "sourceRevision", "generationId", "vmId", "name"), sys.argv[1:]))))
PYTHON
}
restore_api() {
    agent_request -X PUT -H 'Content-Type: application/json' --data-binary "$1" \
        -o "$work/agent-restore.json" -w '%{http_code}' "$agent/v1/filesystem-snapshot-restores/$restore_id"
}
restore_body=$(restore_payload "$retained" "$restore_name")
test "$(restore_api "$restore_body")" = 200
grep -Fq '"state":"pending"' "$work/agent-restore.json"
wait_restore_receipt() {
    local count
    for ((count=0; count<80; count++)); do
        test "$(restore_api "$restore_body")" = 200
        if grep -Fq '"state":"completed"' "$work/agent-restore.json"; then
            return 0
        fi
        if ! grep -Fq '"state":"pending"' "$work/agent-restore.json"; then
            cat "$work/agent-restore.json" >&2
            return 1
        fi
        sleep .25
    done
    return 1
}
wait_restore_receipt
python3 - "$work/agent-restore.json" "$restore_body" <<'PYTHON'
import json
import sys

with open(sys.argv[1]) as source:
    status = json.load(source)
assert status == {"state": "completed", "receipt": json.loads(sys.argv[2]) | {"virtualBytes": 1024**3}}
PYTHON
cp -- "$work/agent-restore.json" "$work/agent-original-receipt.json"
test "$(restore_api "$(restore_payload "$other" "$restore_name")")" = 409
grep -Fq '"code":"snapshot_restore_conflict"' "$work/agent-restore.json"
agent_restored_disk="/var/lib/private/bbhyper-guest-$restore_id/disk.qcow2"
agent_disk_sha=$(sha256sum "$agent_restored_disk")
rm -- "/etc/bbhyper/vms/.snapshot-restores/$restore_id/result.json"
mv -- "/etc/bbhyper/vms/$restore_id.json" "$work/agent-published-definition.json"
systemctl restart bbh-agent.service
wait_restore_receipt
cmp "$work/agent-original-receipt.json" "$work/agent-restore.json"
test "$(sha256sum "$agent_restored_disk")" = "$agent_disk_sha"
test "$(systemctl show --property=ActiveState --value "bbhyper-vm@$restore_id.service")" = inactive
qemu-img convert -f qcow2 -O raw "$agent_restored_disk" "$work/agent-restored.raw"
test "$(debugfs -R 'cat /proof' "$work/agent-restored.raw" 2>/dev/null)" = 'before snapshot'
test "$(sha256sum "$disk")" = "$source_sha"
echo BBHYPER_INSTALLED_FILESYSTEM_AGENT_RESTORE_OK
if $firmware; then
    saved_firmware="/etc/bbhyper/vms/.guest-filesystems/$vm/snapshot-state-$retained"
    live_firmware="${disk%/*}"
    recovered_firmware="${agent_restored_disk%/*}"
    for state_file in efi-vars.fd tpm/tpm2-00.permall; do
        cmp "$saved_firmware/$state_file" "$recovered_firmware/$state_file"
        if cmp -s "$saved_firmware/$state_file" "$live_firmware/$state_file"; then
            echo "Guest did not change $state_file after capture" >&2
            exit 1
        fi
    done
    test ! -e "/etc/bbhyper/vms/.guest-filesystems/$vm/snapshot-state-$expired"
    python3 - "/etc/bbhyper/vms/$restore_id.json" "$iso" "$digest" <<'PYTHON'
import json
import pathlib
import sys

path = pathlib.Path(sys.argv[1])
definition = json.loads(path.read_text())
assert definition["guestFirmware"] == {"mode": "uefi", "tpm2": True}
definition.update(iso=sys.argv[2], isoSha256=sys.argv[3])
path.write_text(json.dumps(definition))
PYTHON
    restored_unit="bbhyper-vm@$restore_id.service"
    install -d -m 0755 "/etc/systemd/system/$restored_unit.d"
    install -m 0644 "/etc/systemd/system/$unit.d/90-fixture-tcg.conf" "/etc/systemd/system/$restored_unit.d/"
    systemctl daemon-reload
    "$compute" start "$restore_id"
    qga verify "$restore_id"
    qga write "$restore_id"
    echo BBHYPER_INSTALLED_FILESYSTEM_FIRMWARE_OK
fi
echo BBHYPER_INSTALLED_FILESYSTEM_RESTORE_OK

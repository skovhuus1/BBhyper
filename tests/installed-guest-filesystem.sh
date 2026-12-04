#!/bin/bash
set -euo pipefail
umask 077

compute=/usr/lib/bbhyper/bbhyper-compute
work=$(mktemp -d)
vm=
finish() {
    local status=$?
    if ((status != 0)); then
        if [[ -n $vm ]]; then
            journalctl --boot --no-pager -n 36 -u "bbhyper-vm@$vm.service" -u "bbhyper-guest-filesystem@$vm--*.service" || true
        fi
        echo BBHYPER_INSTALLED_FILESYSTEM_FAILED
    fi
    rm -rf -- "$work"
}
trap finish EXIT
trap 'printf "Installed filesystem snapshot failed at line %d (exit %d).\n" "$LINENO" "$?" >&2' ERR

media=/var/lib/bbhyper/content/iso
iso=bbh-ci-filesystem-guest.iso
install -m 0644 "/usr/lib/bbhyper/$iso" "$media/$iso"
digest=$(sha256sum "$media/$iso")
digest=${digest%% *}
"$compute" define --name 'Filesystem snapshot fixture' --vcpus 1 --ram 384 --disk 1 \
    --iso "$iso" --iso-sha256 "$digest" --guest-agent > "$work/definition.json"
vm=$(python3 -c 'import json,sys,uuid; machine=json.load(sys.stdin); assert machine["guestAgentEnabled"]; print(uuid.UUID(machine["id"]))' \
    < "$work/definition.json")
unit="bbhyper-vm@$vm.service"
disk="/var/lib/private/bbhyper-guest-$vm/disk.qcow2"
install -d -m 0700 /var/lib/private "${disk%/*}"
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
    python3 - "/run/bbhyper-guest-$vm/guest-agent.sock" "$1" <<'PYTHON'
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


for attempt in range(40):
    try:
        conn, stream = open_agent(sys.argv[1])
        break
    except (OSError, RuntimeError):
        if attempt == 39:
            raise
        time.sleep(0.25)
with conn, stream:
    send(stream, "guest-fsfreeze-status")
    assert receive(stream) == "thawed"
    if sys.argv[2] == "write":
        send(stream, "guest-exec", {"path": "/bin/write-test-filesystem"})
        pid = receive(stream)["pid"]
        for attempt in range(15):
            send(stream, "guest-exec-status", {"pid": pid})
            state = receive(stream)
            if state["exited"]:
                assert state["exitcode"] == 0
                break
            time.sleep(0.15)
        else:
            raise RuntimeError("guest did not write the post-snapshot marker")
        send(stream, "guest-shutdown", {"mode": "powerdown"})
PYTHON
}

qga ready
operation=$(< /proc/sys/kernel/random/uuid)
name=$("$compute" guest-filesystem-snapshot "$vm" "$operation")
test "$name" = "bbh-$operation"
test "$("$compute" guest-filesystem-snapshot "$vm" "$operation")" = "$name"
plan=$(< /proc/sys/kernel/random/uuid)
other_plan=$(< /proc/sys/kernel/random/uuid)
expired=$(< /proc/sys/kernel/random/uuid)
other=$(< /proc/sys/kernel/random/uuid)
retained=$(< /proc/sys/kernel/random/uuid)
test "$("$compute" guest-filesystem-roll "$vm" "$expired" "$plan" 1)" = "bbh-$expired"
test "$("$compute" guest-filesystem-roll "$vm" "$other" "$other_plan" 1)" = "bbh-$other"
test "$("$compute" guest-filesystem-roll "$vm" "$retained" "$plan" 1)" = "bbh-$retained"
test "$("$compute" guest-filesystem-roll "$vm" "$expired" "$plan" 1)" = "bbh-$expired"
qga write
for ((waited=0; waited<80; waited++)); do
    if [[ $(systemctl show --property=ActiveState --value "$unit") == inactive ]]; then
        break
    fi
    sleep 0.25
done
test "$(systemctl show --property=ActiveState --value "$unit")" = inactive
test "$("$compute" guest-filesystem-roll "$vm" "$expired" "$plan" 1)" = "bbh-$expired"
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
echo BBHYPER_INSTALLED_FILESYSTEM_RESTORE_OK

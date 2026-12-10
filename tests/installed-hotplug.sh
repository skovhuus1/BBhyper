#!/bin/bash

# Sourced in a subshell by the installed all-in-one smoke test.
hotplug_vm=$(< /proc/sys/kernel/random/uuid)
hotplug_url="$origin/api/v1/hosts/$host/vms/$hotplug_vm"
hotplug_media=bbh-ci-hotplug.iso
install -m 0644 "/usr/lib/bbhyper/$hotplug_media" "$store/$hotplug_media"

hotplug_inventory() {
    network_request -X POST "$origin/api/v1/hosts/$host/refresh" > /dev/null
    request -b "$cookiejar" "$origin/api/v1/inventory" |
        python3 -c 'import json,sys; print(json.dumps(next(row for row in json.load(sys.stdin)["resources"] if row["externalId"] == sys.argv[1] and row["hostId"] == sys.argv[2] and not row.get("stale"))))' "$1" "$host"
}

hotplug_revision() {
    hotplug_inventory "$1" | python3 -c 'import json,sys; print(json.load(sys.stdin)["configurationRevision"])'
}

submit_hotplug() {
    local route=$1 operation=$2 revision=$3 property=$4 value=$5 status
    status=$(network_request --no-fail -o "$temp/hotplug-accepted" -w '%{http_code}' -X PATCH \
        --data-binary "$(printf '{"id":"%s","revision":"%s","%s":%s}' "$operation" "$revision" "$property" "$value")" "$route")
    if [[ $status != 202 ]]; then
        printf 'VM hotplug %s (%s) returned HTTP %s\n' "${route##*/}" "$property" "$status" >&2
        cat -- "$temp/hotplug-accepted" >&2
        return 1
    fi
}

edit_hotplug() {
    local route=$1 name=$2 value=$3
    hotplug_operation=$(< /proc/sys/kernel/random/uuid)
    hotplug_previous_revision=$hotplug_current_revision
    submit_hotplug "$hotplug_url/$route" "$hotplug_operation" "$hotplug_current_revision" "$name" "$value"
    wait_job "$hotplug_operation" "$temp/hotplug-job"
    hotplug_current_revision=$(python3 -c 'import json,sys; job=json.load(sys.stdin); assert job["kind"] == "vm.edit"; print(job["result"]["revision"])' < "$temp/hotplug-job")
}

start_hotplug_console() {
    hotplug_serial="$temp/hotplug-serial-$1"
    : > "$hotplug_serial"
    python3 - "$hotplug_vm" >> "$hotplug_serial" <<'PYTHON' &
import socket
import sys
import time

path = f"/run/bbhyper-guest-{sys.argv[1]}/serial.sock"
deadline = time.monotonic() + 120
with socket.socket(socket.AF_UNIX) as serial:
    while True:
        try:
            serial.connect(path)
            break
        except (FileNotFoundError, ConnectionRefusedError):
            if time.monotonic() >= deadline:
                raise
            time.sleep(0.25)
    while chunk := serial.recv(8192):
        sys.stdout.buffer.write(chunk)
        sys.stdout.buffer.flush()
PYTHON
    hotplug_serial_pid=$!
}

read_hotplug_guest() {
    local phase=$1 offset=$2 cpu=$3 memory=$4 mac=$5 disks=$6 budget=120
    # Firmware and early Linux boot on nested KVM can use most of two
    # minutes before the guest starts sending readiness markers.
    case "$phase" in
        baseline|restarted) budget=240 ;;
    esac
    if python3 - "$hotplug_serial" "$phase" "$offset" "$cpu" "$memory" "$mac" "$disks" "$budget" <<'PYTHON'
from collections import deque
import sys
import time
from uuid import UUID

path, phase, offset, cpu, memory, mac, disks, budget = sys.argv[1:]
required = {"BBH_DISK_DATA_PRESENT"}
if disks == "two":
    required.add("BBH_DISK_SECOND_PRESENT")
started = time.monotonic()
deadline = started + int(budget)
boot = None
cpu_ready = network_ready = False
memory_kib = 0
written = set()
recent = deque(maxlen=12)
with open(path, "rb") as serial:
    serial.seek(int(offset))
    pending = b""
    while time.monotonic() < deadline:
        chunk = serial.read(8192)
        if not chunk:
            time.sleep(0.2)
            continue
        lines = (pending + chunk).split(b"\n")
        pending = lines.pop()
        for line in lines:
            text = line.decode(errors="replace").strip()
            if text:
                recent.append(text[:220])
            fields = text.split()
            if len(fields) < 2:
                continue
            marker, observed_boot, *values = fields
            if marker not in required | {"BBHYPER_HOTPLUG_CPUS", "BBHYPER_MEMORY", "BBH_HOTPLUG_PROBE"}:
                continue
            assert str(UUID(observed_boot)) == observed_boot, fields
            if boot is None:
                boot = observed_boot
            assert observed_boot == boot, f"The guest rebooted while collecting state: {boot} -> {observed_boot}"
            if marker in required:
                written.add(marker)
            elif marker == "BBHYPER_HOTPLUG_CPUS":
                cpu_ready = values == [cpu]
            elif marker == "BBHYPER_MEMORY":
                memory_kib = int(values[0])
            elif marker == "BBH_HOTPLUG_PROBE":
                network_ready = not mac or mac in values
            if cpu_ready and memory_kib >= int(memory) and network_ready and written == required:
                print(f"VM hotplug guest ready ({phase}) after {time.monotonic() - started:.1f}s", file=sys.stderr)
                print(boot, memory_kib)
                raise SystemExit(0)

for line in recent:
    print(f"VM hotplug serial ({phase}): {line}", file=sys.stderr)
raise RuntimeError(f"Guest did not confirm the requested hardware ({phase} after {budget}s): "
                   f"{boot=}, {cpu_ready=}, {memory_kib=}, {network_ready=}, {written=}")
PYTHON
    then
        return 0
    fi
    guest_boot_diagnostics "$hotplug_vm" >&2 || true
    return 1
}

unsupported=$(< /proc/sys/kernel/random/uuid)
submit_hotplug "$origin/api/v1/hosts/$host/vms/$vm/data-disks" "$unsupported" "$(hotplug_revision "$vm")" diskGiB 1
if wait_job "$unsupported" "$temp/hotplug-unsupported" 2>/dev/null; then
    echo "Attached a data disk to a running guest without a prepared controller." >&2
    exit 1
fi
grep -Fq '"errorCode":"vm_data_disk_unsupported"' "$temp/hotplug-unsupported"

printf '{"id":"%s","name":"CI hotplug VM","vcpus":1,"memoryMiB":384,"diskGiB":1,"start":false,"iso":"%s"}' "$hotplug_vm" "$hotplug_media" > "$temp/hotplug-create"
create "$temp/hotplug-create" > "$temp/hotplug-created"
wait_job "$hotplug_vm" "$temp/hotplug-create-job"
hotplug_current_revision=$(hotplug_revision "$hotplug_vm")
edit_hotplug cpu-hotplug capacity 2
edit_hotplug memory-hotplug capacityMiB 640
edit_hotplug network-hotplug enabled true
edit_hotplug data-disks controller true
edit_hotplug data-disks diskGiB 1
first_disk=$hotplug_operation
hotplug_inventory "$hotplug_vm" | python3 -c '
import json,sys
vm = json.load(sys.stdin)
assert vm["status"] == "stopped" and vm["dataDiskController"], vm
disk, = vm["dataDisks"]
assert (disk["id"], disk["slot"], disk["sizeGiB"]) == (sys.argv[1], 1, 1), disk
assert not disk.get("attached", False), disk
assert disk["backing"]["device"].startswith("/dev/") and disk["backing"]["disks"], disk
assert disk["allocatedBytes"] >= 0 and disk["snapshotDependencies"]["snapshots"] == 0, disk
' "$first_disk"

power_job "$hotplug_vm" start running
start_hotplug_console first-boot
boot_probe=$(read_hotplug_guest baseline 0 0 1 "" one)
read -r boot_id baseline_kib <<< "$boot_probe"
echo BBHYPER_INSTALLED_VM_HOTPLUG_BASELINE_OK
expanded_offset=$(stat -c '%s' "$hotplug_serial")
edit_hotplug cpu-hotplug vcpus 2
edit_hotplug memory-hotplug memoryMiB 512
generation=$(request -b "$cookiejar" "$origin/api/v1/inventory" | python3 -c '
import json,re,sys
host,=(host for host in json.load(sys.stdin)["hosts"] if host["id"] == sys.argv[1])
group,=(group for group in host["capabilities"]["portGroups"] if group["vlan"] == 203)
assert group["name"] == "Testnet" and re.fullmatch(r"[a-f0-9]{64}", group.get("generation", "")), group
print(group["generation"])
' "$host")
edit_hotplug network-hotplug adapter "$(printf '{"slot":1,"vlan":203,"generation":"%s"}' "$generation")"
edit_hotplug data-disks diskGiB 2
second_disk=$hotplug_operation
submit_hotplug "$hotplug_url/data-disks" "$hotplug_operation" "$hotplug_previous_revision" diskGiB 2
wait_job "$hotplug_operation" "$temp/hotplug-replay"
cmp "$temp/hotplug-job" "$temp/hotplug-replay"
hotplug_mac=$(hotplug_inventory "$hotplug_vm" | python3 -c '
import json,sys
vm=json.load(sys.stdin)
assert vm["status"]=="running" and vm["actualVcpus"]==2 and vm["installedMemoryMiB"]==512,vm
disks = vm["dataDisks"]
assert [(disk["id"], disk["slot"], disk["sizeGiB"], disk["attached"]) for disk in disks] == [
    (sys.argv[1], 1, 1, True), (sys.argv[2], 2, 2, True)
], disks
nic,=vm["additionalNetworkAdapters"]
assert nic["slot"]==1 and nic["vlan"]==203 and nic["generation"]==sys.argv[3],nic
assert nic.get("model","virtio-net-pci")=="virtio-net-pci",nic
print(nic["macAddress"])
' "$first_disk" "$second_disk" "$generation")
expanded_probe=$(read_hotplug_guest expanded "$expanded_offset" 0-1 "$((baseline_kib + 112 * 1024))" "$hotplug_mac" two)
test "${expanded_probe%% *}" = "$boot_id"
echo BBHYPER_INSTALLED_VM_HOTPLUG_RUNNING_OK

power_job "$hotplug_vm" force-stop stopped
wait "$hotplug_serial_pid"
power_job "$hotplug_vm" start running
start_hotplug_console second-boot
restarted_probe=$(read_hotplug_guest restarted 0 0-1 "$((baseline_kib + 112 * 1024))" "$hotplug_mac" two)
test "${restarted_probe%% *}" != "$boot_id"
power_job "$hotplug_vm" force-stop stopped
wait "$hotplug_serial_pid"

delete_hotplug=$(< /proc/sys/kernel/random/uuid)
network_request -X DELETE --data-binary "$(printf '{"id":"%s","revision":"%s","confirmName":"CI hotplug VM","diskPolicy":"delete"}' "$delete_hotplug" "$hotplug_current_revision")" \
    "$hotplug_url" > "$temp/hotplug-delete"
wait_job "$delete_hotplug" "$temp/hotplug-deleted"
grep -Fq '"dataDiskCount":2' "$temp/hotplug-deleted"
test ! -e "/var/lib/private/bbhyper-guest-$hotplug_vm"
echo BBHYPER_INSTALLED_VM_HOTPLUG_OK

"""Root-side helper for a disposable two-host live migration test."""

import base64
import hashlib
import json
import os
from pathlib import Path
import re
import socket
import stat
import subprocess
import sys
import tempfile
import time
import uuid


STAMP_OFFSET = 16 * 512
GUEST_WRITE_OFFSET = 8 * 512
READ_MEMORY = 0xfe
TARGET_WRITES = tuple(range(193, 197))


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def command(*args):
    return subprocess.check_output(args, text=True, timeout=8).strip()


def boot_identity():
    return {
        "nodeId": Path("/etc/bbhyper-agent/agent-id").read_text().strip(),
        "bootId": Path("/proc/sys/kernel/random/boot_id").read_text().strip(),
    }


def unit_status(vm):
    unit = f"bbhyper-vm@{vm}.service"
    output = subprocess.run(
        ["systemctl", "show", unit, "-p", "LoadState", "-p", "ActiveState",
         "-p", "MainPID", "-p", "InvocationID", "-p", "ControlGroup"],
        text=True, stdout=subprocess.PIPE, check=False, timeout=8,
    )
    fields = dict(line.split("=", 1) for line in output.stdout.splitlines())
    require(len(fields) == 5 and (output.returncode == 0 or fields["LoadState"] == "not-found"),
            f"Cannot determine systemd state of {unit}")
    return fields


def cgroup_empty(vm, group):
    require(group.startswith("/") and ".." not in Path(group).parts
            and Path(group).name == f"bbhyper-vm@{vm}.service", "Unexpected VM cgroup")
    try:
        events = (Path("/sys/fs/cgroup") / group.lstrip("/") / "cgroup.events").read_text()
    except FileNotFoundError:
        return True
    return "populated 0" in events.splitlines()


def pool_name(guid):
    names = [name for name, value in (line.split("\t") for line in
             command("zpool", "list", "-Hp", "-o", "name,guid").splitlines()) if value == guid]
    require(len(names) == 1 and re.fullmatch(r"[a-zA-Z][a-zA-Z0-9._:-]*", names[0]),
            f"Expected one local OpenZFS pool with GUID {guid}")
    return names[0]


def rolling_storage_health(guid):
    result = {"identity": boot_identity(), "cachePresent": Path("/etc/zfs/zpool.cache").is_file()}
    units = ("zfs-import-cache.service", "zfs-import.target", "bbhyper-vm-disk.socket")
    result["units"] = command("systemctl", "show", "-p", "Id", "-p", "ActiveState", "-p", "Result", *units)
    try:
        pool = pool_name(guid)
    except (RuntimeError, subprocess.CalledProcessError, subprocess.TimeoutExpired) as error:
        result["poolError"] = type(error).__name__
        return result
    probes = {
        "poolStatus": ("zpool", "status", "-Pp", pool),
        "devices": ("lsblk", "-pno", "PATH,SERIAL,PARTUUID"),
        "poolProperties": ("zpool", "get", "-Hp", "-o", "property,value", "health,readonly,cachefile", pool),
        "rootDataset": ("zfs", "list", "-Hp", "-d", "0", "-t", "filesystem", "-o", "name,available,readonly", pool),
    }
    for key, args in probes.items():
        try:
            result[key] = command(*args)
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as error:
            result[key] = type(error).__name__
    return result


def rolling_activation_health(vm, operation):
    require(str(uuid.UUID(operation)) == operation, "Expected a canonical migration op")
    journal = Path("/etc/bbhyper/vms")
    marker = journal / f".live-destination-{vm}-{operation}.json"
    adopted = journal / f".live-disk-adoption-{operation}.json"
    output = command("journalctl", "--no-pager", "-o", "cat", "-u", "bbh-agent.service", "-n", "200")
    attempts = []
    for line in output.splitlines():
        if "Live migration destination activation failed" in line and f"handoff={operation}" in line:
            fields = re.search(r" stage=([a-z-]+) cause=([A-Za-z0-9._*-]+)", line)
            if fields:
                attempts.append({"stage": fields[1], "cause": fields[2]})
    record = json.loads(marker.read_text()) if marker.is_file() else {}
    volumes = []
    relevant = {f"bbhyper-vm-{vm}", f"bbhyper-incoming-{operation}"}
    for line in command("zfs", "list", "-Hpt", "volume", "-o", "name,guid,volsize,readonly").splitlines():
        name, guid, size, readonly = line.split("\t")
        if name.rsplit("/", 1)[-1] in relevant:
            link = Path("/dev/zvol") / name.replace(" ", "+")
            volumes.append({"name": name, "guid": guid, "size": size, "readonly": readonly,
                            "link": str(link.resolve()) if link.is_symlink() else None,
                            "devicePresent": link.is_block_device()})
    return {"running": destination_running(Path(f"/run/bbhyper-guest-{vm}")),
            "unit": unit_status(vm)["ActiveState"], "diskAdoptionWritten": adopted.is_file(),
            "activationMarked": bool(record), "activationConfirmed": record.get("confirmed") is True,
            "attempts": attempts, "volumes": volumes}


def managed_disk(vm, pool, guid, definition, capacity=1 << 30):
    expected = definition["zfsVolume"]
    dataset = f"{pool}/bbhyper-vm-{vm}"
    properties = dict(line.split("\t") for line in command(
        "zfs", "get", "-Hp", "-o", "property,value",
        "guid,type,volsize,org.bbhyper:vm-disk", dataset).splitlines())
    require(expected["poolGuid"] == guid and expected["volumeGuid"] == properties["guid"]
            and properties["type"] == "volume" and properties["volsize"] == str(capacity)
            and properties["org.bbhyper:vm-disk"] == vm, "Unexpected test volume identity")
    return Path("/dev/zvol") / dataset


def seed_linux_disk(vm, options, pool, status, definition_path):
    definition = json.loads(definition_path.read_bytes())
    disk_gib = options["diskGiB"]
    expected_size = options["imageBytes"]
    require(1 <= disk_gib <= 4 and 0 < expected_size <= 1 << 30
            and re.fullmatch(r"[a-f0-9]{64}", options["sha256"]), "Invalid Linux disk fixture bounds")
    require(definition["id"] == vm and definition["name"] == f"bbh-rolling-test-{vm}"
            and definition["diskGiB"] == disk_gib and status["ActiveState"] == "inactive"
            and status["MainPID"] == "0", "Only the stopped disposable Linux VM can receive a fixture disk")
    capacity = disk_gib << 30
    disk = managed_disk(vm, pool, options["pool"], definition, capacity)
    require(stat.S_ISBLK(disk.stat().st_mode), "Expected an OpenZFS block device")
    with tempfile.NamedTemporaryFile(prefix="bbh-rolling-guest-", suffix=".qcow2", dir="/var/tmp") as image:
        digest = hashlib.sha256()
        remaining = expected_size
        while remaining:
            data = sys.stdin.buffer.read(min(remaining, 1 << 20))
            require(bool(data), "The test disk transfer ended before the expected size")
            image.write(data)
            digest.update(data)
            remaining -= len(data)
        require(not sys.stdin.buffer.read(1) and digest.hexdigest() == options["sha256"],
                "The test disk transfer size or digest did not match")
        image.flush()
        details = json.loads(command("qemu-img", "info", "--output=json", "-f", "qcow2", image.name))
        require(details["virtual-size"] == capacity and not details.get("backing-filename"),
                "Expected a self-contained QCOW2 disk matching the reserved volume")
        require(unit_status(vm)["ActiveState"] == "inactive", "The test VM started during disk preparation")
        subprocess.run(["qemu-img", "convert", "-f", "qcow2", "-O", "raw", "-n", "-S", "0", image.name, str(disk)],
                       check=True, timeout=100)
        subprocess.run(["qemu-img", "compare", "-f", "qcow2", "-F", "raw", image.name, str(disk)],
                       check=True, timeout=100, stdout=subprocess.DEVNULL)
    return {"volume": definition["zfsVolume"], "sha256": digest.hexdigest()}


def with_disk(vm, options, pool, status, definition_path):
    definition = json.loads(definition_path.read_bytes())
    require(definition["id"] == vm and definition["name"] == f"bbh-migration-test-{vm}",
            "VM is not the disposable fixture")
    path = managed_disk(vm, pool, options["pool"], definition)
    if options["action"] == "seed":
        require(status["ActiveState"] == "inactive" and status["MainPID"] == "0",
                "The disposable VM must be stopped before seeding")
        flags = os.O_RDWR | os.O_EXCL
    else:
        flags = os.O_RDONLY

    fd = os.open(path, flags)
    try:
        require(stat.S_ISBLK(os.fstat(fd).st_mode), "Expected an OpenZFS block device")
        if options["action"] == "seed":
            seed_disk(fd, vm, options["bootSector"], options["stamp"])
        return {"volume": definition["zfsVolume"], "unit": status, "ownership": definition.get("ownership"),
                "stamp": os.pread(fd, 32, STAMP_OFFSET).hex(), "write": os.pread(fd, 1, GUEST_WRITE_OFFSET)[0]}
    finally:
        os.close(fd)


def seed_disk(fd, vm, encoded_sector, stamp):
    sector = base64.b64decode(encoded_sector, validate=True)
    stamp = bytes.fromhex(stamp)
    require(len(sector) == 512 and sector[-2:] == b"\x55\xaa" and len(stamp) == 32, "Invalid test fixture")
    require(unit_status(vm)["ActiveState"] == "inactive", "The test VM started during disk preparation")
    for offset, data in ((0, sector), (STAMP_OFFSET, stamp)):
        require(os.pread(fd, len(data), offset) == bytes(len(data)), "Test storage is not blank")
    for offset, data in ((0, sector), (STAMP_OFFSET, stamp)):
        require(os.pwrite(fd, data, offset) == len(data), "Incomplete test disk write")
    os.fsync(fd)


def emit(event, value):
    print(json.dumps({"event": event, "value": value}), flush=True)


def destination_running(runtime):
    try:
        with socket.socket(socket.AF_UNIX) as qmp:
            qmp.settimeout(0.25)
            qmp.connect(str(runtime / "qmp.sock"))
            with qmp.makefile("rb") as reader:
                if not json.loads(reader.readline()).get("QMP"):
                    return False
                for request in ("qmp_capabilities", "query-status"):
                    qmp.sendall(json.dumps({"execute": request}).encode() + b"\r\n")
                    while reply := reader.readline():
                        message = json.loads(reply)
                        if "return" in message or "error" in message:
                            break
                    else:
                        return False
                return message.get("return", {}).get("running") is True
    except (OSError, ValueError):
        return False


def serial_command(connection, value):
    connection.sendall(bytes([value]))
    reply = connection.recv(1)
    while reply == b"B":  # An initial SeaBIOS guest boot marker can still be queued.
        reply = connection.recv(1)
    if not reply:
        raise ConnectionError("Guest serial connection closed")
    require(reply[0] != 0xff, "Guest reported a BIOS disk write error")
    return reply[0]


def workload(runtime, role, timeout):
    deadline = time.monotonic() + timeout
    with socket.socket(socket.AF_UNIX) as serial:
        serial.settimeout(1)
        while time.monotonic() < deadline:
            if role == "source" or destination_running(runtime):
                try:
                    serial.connect(str(runtime / "serial.sock"))
                    break
                except (FileNotFoundError, ConnectionRefusedError):
                    pass
            time.sleep(0.05)
        else:
            raise TimeoutError(f"{role} guest did not become available")

        if role == "destination":
            emit("continued", serial_command(serial, READ_MEMORY))
            for value in TARGET_WRITES:
                require(serial_command(serial, value) == value, "Incorrect destination write acknowledgement")
                emit("ack", value)
            return

        index = 0
        while time.monotonic() < deadline:
            value = index % 64 + 1
            emit("pending", value)
            try:
                observed = serial_command(serial, value)
            except (TimeoutError, ConnectionError):
                emit("interrupted", value)
                return
            require(observed == value, "Incorrect source write acknowledgement")
            emit("ack", value)
            index += 1
            time.sleep(0.05)
        raise TimeoutError("Source workload did not see the cutover")


def main(options):
    require(os.geteuid() == 0, "The SSH user needs root or sudo -n")
    vm = options["vm"]
    require(str(uuid.UUID(vm)) == vm, "Expected a canonical UUID")
    if options["action"] == "workload":
        workload(Path(f"/run/bbhyper-guest-{vm}"), options["role"], options["timeout"])
        return
    if options["action"] == "rolling-storage-health":
        print(json.dumps(rolling_storage_health(options["pool"])))
        return
    if options["action"] == "rolling-activation-health":
        print(json.dumps(rolling_activation_health(vm, options["operation"])))
        return
    if options["action"] == "boot":
        version = command("/usr/lib/bbhyper/bbhyper-agent", "--version")
        require(Path("/etc/bbhyper/version").read_text().strip() == "BBHyper " + version,
                "The agent binary and installed version file differ")
        print(json.dumps({"identity": boot_identity(), "version": version,
                          "kernel": Path("/proc/sys/kernel/osrelease").read_text().strip(),
                          "poolName": pool_name(options["pool"])}))
        return
    pool = pool_name(options["pool"])
    status = unit_status(vm)
    path = Path("/etc/bbhyper/vms") / f"{vm}.json"
    identity = boot_identity()
    if options["action"] == "preflight":
        require(not path.exists() and status["MainPID"] == "0", f"Test VM already exists on {pool}")
        result = {"poolName": pool, "identity": identity}
    elif options["action"] == "fence":
        result = {"unit": status, "empty": cgroup_empty(vm, options["group"])}
    elif options["action"] == "seed-linux":
        result = seed_linux_disk(vm, options, pool, status, path)
    else:
        result = with_disk(vm, options, pool, status, path)
    print(json.dumps({**result, "identity": identity}))


if __name__ == "__main__":
    main(json.loads(sys.argv[1]))

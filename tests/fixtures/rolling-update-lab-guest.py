"""Start the disposable writing guest on the installed lab's source host."""

import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import subprocess
import sys
import time
from uuid import UUID, uuid4


lab = runpy.run_path(str(Path(__file__).with_name("rolling-update-lab-enroll.py")))
backup = runpy.run_path(str(Path(__file__).with_name("rolling-update-lab-backup.py")))
admission = runpy.run_path(str(Path(__file__).with_name("rolling-update-lab-admission.py")))
acceptance = lab["acceptance"]
Host = acceptance["Host"]
GuestWitness = acceptance["GuestWitness"]
ManagementError = acceptance["ManagementError"]
require = acceptance["require"]
VLAN = 204
SECONDARY_VLAN = 205
NETWORKS = {VLAN: "Rolling guest lab", SECONDARY_VLAN: "Rolling guest lab secondary"}
GUEST_IP = backup["guest_fixture"]["GUEST_IP"]
SECONDARY_IP = backup["guest_fixture"]["SECONDARY_IP"]
LAB_PORTS = {"10.77.34.3": ("52:54:00:bb:34:03", "52:54:00:bb:35:03"),
             "10.77.34.4": ("52:54:00:bb:34:04", "52:54:00:bb:35:04")}


def observe_lab_uplink(api, host, address):
    ports, _ = api.request(f"/api/v1/hosts/{host.id}/network/uplinks")
    management_mac, guest_mac = LAB_PORTS[address]
    management_ports = [port for port in ports if port["device"]["mac"] == management_mac]
    guest_ports = [port for port in ports if port["device"]["mac"] == guest_mac]
    require(len(management_ports) == len(guest_ports) == 1,
            f"Management did not identify both lab interfaces on {address}")
    require(management_ports[0].get("blocked") == "uplink_protected" and not management_ports[0].get("binding"),
            f"The management interface was not protected on {address}")
    return guest_ports[0]


def connect_lab_uplink(api, host, address, groups):
    root = f"/api/v1/hosts/{host.id}/network/uplinks"
    port = observe_lab_uplink(api, host, address)
    require(not port.get("blocked"), f"The dedicated lab interface was unavailable on {address}")
    operation = str(uuid4())
    preview, _ = api.request(root + "/preview", 200, {
        "id": operation, "interface": port["device"]["interface"], "vlans": [group["vlan"] for group in groups],
    })
    require(preview["device"] == port["device"] and preview.get("before") == port.get("binding")
            and preview["after"] == uplink_binding(operation, groups),
            f"Management preview did not match the dedicated port on {address}")
    request = {"id": operation, **preview}
    location = api.queue(root, request, "network.uplink.change", host.id)
    require(api.queue(root, request, "network.uplink.change", host.id) == location,
            f"Replaying the approved uplink changed its operation on {address}")
    job = api.await_job(location, 100)
    require(job["result"]["device"] == port["device"] and job["result"].get("before") == port.get("binding")
            and job["result"]["after"] == uplink_binding(operation, groups)
            and "previewToken" not in job["request"], f"The uplink job returned the wrong receipt on {address}")
    return operation


def uplink_binding(operation, groups):
    return {"operation": operation, "groups": groups}


def prepare_migration_network(api, host, address):
    root = f"/api/v1/hosts/{host.id}/network"
    migration, _ = api.request(root + "/migration")
    endpoints = [entry for entry in migration["options"] if entry["address"] == address and entry["vlan"] == 0]
    require(len(endpoints) == 1, f"No unambiguous migration interface on {address}")
    api.request(root + "/migration", body={"endpoint": endpoints[0], "revision": migration["revision"]}, method="PUT")


def prepare_shared_port_group(api, host_ids, vlan, name):
    root = "/api/v1/network/shared-port-groups"
    operation = str(uuid4())
    preview, _ = api.request(root + "/preview", 200, {
        "id": operation, "hostIds": host_ids, "vlan": vlan, "name": name,
    })
    require(preview["clusterId"] == os.environ["BBHYPER_LAB_CLUSTER_ID"]
            and preview["vlan"] == vlan and preview["name"] == name
            and [entry["hostId"] for entry in preview["hosts"]] == host_ids
            and all(entry["plan"]["shared"] is True and entry["plan"]["switch"] == "bbhyper-sw0"
                    for entry in preview["hosts"]), "Management preview did not match the two hosts and their shared port group")
    request = {"id": operation, "previewToken": preview["previewToken"]}
    try:
        api.request(root, 202, request)
    except ManagementError as error:
        require(error.status == 400 and "shared_port_group_network_confirmation" in str(error),
                "Management did not request confirmation of the shared network")
    else:
        raise RuntimeError("Management allowed shared port group creation without confirmation")
    location = api.queue(root, {**request, "sharedNetworkConfirmed": True}, "network.portgroup.create-shared", host_ids[0])
    require(api.queue(root, {**request, "sharedNetworkConfirmed": True}, "network.portgroup.create-shared", host_ids[0]) == location,
            "The confirmed port group submission changed identity during retry")
    result = api.await_job(location, 100)["result"]
    generation = hashlib.sha256(f"bbhyper-port-group:{operation}".encode()).hexdigest()
    require(result["generation"] == generation and result["hosts"] == [
        {"hostId": host_id, "confirmed": True} for host_id in host_ids
    ], "Management did not confirm the same generation on both hosts")
    return {"vlan": vlan, "generation": generation}


def prepare_shared_guest_network(api, hosts, addresses):
    require(tuple(addresses) == ("10.77.34.3", "10.77.34.4"), "Guest network is limited to the two disposable compute hosts")
    # The outer harness connects both dedicated ports to the same isolated L2 segment.
    for host in hosts:
        api.refresh(host)
    host_ids = sorted(host.id for host in hosts)
    groups = [prepare_shared_port_group(api, host_ids, vlan, name) for vlan, name in NETWORKS.items()]
    confirm_shared_guest_network(api, hosts, groups)
    operations = {host.id: connect_lab_uplink(api, host, address, groups)
                  for host, address in zip(hosts, addresses, strict=True)}
    confirm_lab_uplinks(api, hosts, addresses, groups, operations)
    save_shared_network_proof(groups, operations)
    print("BBHYPER_ROLLING_LAB_SHARED_GUEST_NETWORK_READY", VLAN, SECONDARY_VLAN, flush=True)
    print("BBHYPER_ROLLING_LAB_MANAGED_UPLINKS_READY", VLAN, SECONDARY_VLAN, flush=True)
    return groups


def shared_network_proof():
    return Path(os.environ["BBHYPER_LAB_GUEST_DIR"]) / "shared-guest-network.json"


def save_shared_network_proof(groups, operations):
    shared_network_proof().write_text(json.dumps({"groups": groups, "uplinks": operations}) + "\n", encoding="ascii")


def confirm_lab_uplinks(api, hosts, addresses, groups, operations):
    require(set(operations) == {host.id for host in hosts}, "The test is missing one of its original uplink operations")
    for host, address in zip(hosts, addresses, strict=True):
        expected = uplink_binding(operations[host.id], groups)
        deadline = time.monotonic() + 15
        while True:
            observed = observe_lab_uplink(api, host, address)
            require(observed.get("binding") == expected and not observed.get("blocked"),
                    f"The approved trunk or VLAN generation changed on {address}")
            if observed["linkUp"]:
                break
            require(time.monotonic() < deadline, f"The approved physical port has no link on {address}")
            time.sleep(1)


def confirm_shared_guest_network(api, hosts, groups):
    for host in hosts:
        api.refresh(host)
    inventory, _ = api.request("/api/v1/inventory")
    for host in hosts:
        observed = [entry for item in inventory["hosts"] if item["id"] == host.id and item["status"] == "reachable"
                    for entry in item["capabilities"]["portGroups"] if entry["vlan"] in NETWORKS]
        expected = [{**group, "name": NETWORKS[group["vlan"]]} for group in groups]
        require(sorted(observed, key=lambda group: group["vlan"]) == expected,
                f"Management did not confirm the shared guest network on {host.id}")


def create_linux_guest(api, hosts, addresses, image, groups):
    source = hosts[0]
    info = json.loads(subprocess.check_output(
        ["qemu-img", "info", "--output=json", "-f", "qcow2", image], text=True, timeout=10,
    ))
    disk_gib, tail = divmod(info["virtual-size"], 1 << 30)
    require(not tail and 1 <= disk_gib <= 4 and not info.get("backing-filename"), "Unexpected Linux fixture size or backing image")
    request = {"id": source.vm, "name": f"bbh-rolling-test-{source.vm}", "vcpus": 1, "memoryMiB": 768,
               "diskGiB": disk_gib, "zfsPoolGuid": source.pool, "networkVlan": VLAN,
               "networkGeneration": groups[0]["generation"], "guestAgentEnabled": True, "start": False}
    api.await_job(api.queue(source.path.rsplit("/", 1)[0], request, "vm.create", source.id), 80)
    with image.open("rb") as stream:
        digest = hashlib.file_digest(stream, "sha256").hexdigest()
        stream.seek(0)
        seeded = json.loads(subprocess.check_output(
            source.invocation("seed-linux", diskGiB=disk_gib, imageBytes=image.stat().st_size, sha256=digest),
            stdin=stream, text=True, timeout=360,
        ))
    require(seeded["identity"] == source.identity and seeded["volume"]["poolGuid"] == source.pool
            and seeded["sha256"] == digest, "The Linux disk was not written and verified on the intended source")
    api.refresh(source)
    acceptance["confirm_registration"](api, source, 80)
    inventory, _ = api.request("/api/v1/inventory")
    created = next(resource for resource in inventory["resources"]
                   if resource["hostId"] == source.id and resource["externalId"] == source.vm and resource["kind"] == "vm")
    operation = str(uuid4())
    job, _ = api.request(source.path + "/network-adapters", 202, {
        "id": operation, "revision": created["configurationRevision"],
        "adapters": [{"slot": 1, **groups[1], "model": "virtio-net-pci"}],
    }, method="PATCH")
    require(job["id"] == operation and job["kind"] == "vm.edit" and job["hostId"] == source.id,
            "The secondary adapter change did not identify this VM and host")
    api.await_job("/api/v1/jobs/" + operation, 80)
    backup["create_guest_backup"](api, source, addresses[0])
    admission["prove_reserve_and_start"](api, hosts, addresses, request)


def wait_guest_ssh(address, ssh_config):
    ssh = acceptance["ssh_python"](address, timeout=2, config_file=ssh_config)
    # The first boot provisions cloud-init and SSH while the outer hosts are
    # sharing a nested KVM runner. Keep the final connection error visible.
    deadline = time.monotonic() + 180
    last_error = "no reply"
    while time.monotonic() < deadline:
        try:
            status = subprocess.run([*ssh, "sudo -n true"], stdin=subprocess.DEVNULL,
                                    capture_output=True, text=True, timeout=12, check=False)
        except subprocess.TimeoutExpired:
            last_error = "the SSH command timed out"
        else:
            if status.returncode == 0:
                return
            last_error = status.stderr.strip().splitlines()[-1] if status.stderr.strip() else f"SSH exit {status.returncode}"
            require("Host key verification failed" not in status.stderr, "The SSH guest host key did not match")
        time.sleep(1)
    raise TimeoutError(f"The SSH guest did not become available at {address}: {last_error}")


def confirm_guest_adapters(api, host, groups):
    inventory, _ = api.request("/api/v1/inventory")
    matches = [resource for resource in inventory["resources"]
               if resource["kind"] == "vm" and resource["hostId"] == host.id and resource["externalId"] == host.vm
               and resource["status"] == "running" and not resource.get("stale")]
    require(len(matches) == 1, "The running VM is missing from inventory")
    vm = matches[0]
    mac = backup["guest_fixture"]["guest_mac"]
    primary = mac(host.vm)
    secondary = mac(host.vm, 1)
    adapters = vm.get("additionalNetworkAdapters", [])
    require(primary != secondary and vm.get("networkMac") == primary and vm.get("networkLinkUp") is True
            and vm.get("networkVlan") == groups[0]["vlan"] and vm.get("networkGeneration") == groups[0]["generation"]
            and len(adapters) == 1 and adapters[0]["slot"] == 1 and adapters[0]["macAddress"] == secondary
            and adapters[0]["vlan"] == groups[1]["vlan"] and adapters[0]["generation"] == groups[1]["generation"]
            and adapters[0].get("linkUp") is True, "Inventory did not preserve both active adapter identities and port groups")
    report, _ = api.request(host.path + "/guest-agent")
    require(report.get("state") == "responsive" and report.get("adapterMac") == primary
            and report.get("adapterAddresses") == [GUEST_IP + "/29"]
            and report.get("additionalAdapters") == [{"slot": 1, "mac": secondary, "addresses": [SECONDARY_IP + "/29"]}],
            "The guest did not report the expected MAC and IP for each adapter")


def report_guest_startup(api, source):
    print("BBHYPER_ROLLING_LAB_GUEST_STARTUP_DIAGNOSTICS", source.vm, flush=True)
    try:
        report, _ = api.request(source.path + "/guest-agent")
        print(json.dumps({key: report.get(key) for key in ("state", "adapterMac", "adapterAddresses", "additionalAdapters")}),
              flush=True)
    except (ManagementError, OSError) as exc:
        print(f"Guest agent diagnostics unavailable: {exc}", flush=True)

    program = """
import base64
import gzip
import json
from pathlib import Path
import socket
import subprocess
import sys
import time

vm = sys.argv[1]
runtime = Path(f"/run/bbhyper-guest-{vm}")
unit = f"bbhyper-vm@{vm}.service"
for command in (
    ["systemctl", "show", unit, "-p", "ActiveState", "-p", "Result", "-p", "MainPID"],
    ["journalctl", "--boot", "--no-pager", "-n", "25", "-u", unit],
    ["ip", "-brief", "address"],
    ["ovs-vsctl", "--timeout=3", "show"],
):
    try:
        subprocess.run(command, check=False, timeout=4)
    except (OSError, subprocess.TimeoutExpired) as exc:
        print(f"{command[0]} diagnostics unavailable: {exc}")

def qmp_command(channel, name, arguments=None):
    request = {"execute": name, "id": name}
    if arguments is not None:
        request["arguments"] = arguments
    channel.write(json.dumps(request).encode() + bytes([10]))
    while line := channel.readline():
        response = json.loads(line)
        if response.get("id") != name:
            continue
        if "error" in response:
            raise ValueError(f"{name}: {response['error']}")
        return response["return"]
    raise EOFError(f"no QMP response for {name}")

try:
    with socket.socket(socket.AF_UNIX) as qmp:
        qmp.settimeout(2)
        qmp.connect(str(runtime / "qmp.sock"))
        with qmp.makefile("rwb", buffering=0) as channel:
            json.loads(channel.readline())
            qmp_command(channel, "qmp_capabilities")
            for name in ("query-status", "query-kvm", "query-block"):
                result = qmp_command(channel, name)
                if name == "query-block":
                    result = [{key: entry.get(key) for key in ("removable", "io-status")} |
                              {"file": entry.get("inserted", {}).get("file")} for entry in result]
                print(f"BBHYPER_ROLLING_LAB_GUEST_QMP {name} {json.dumps(result)}", flush=True)
            registers = qmp_command(channel, "human-monitor-command", {"command-line": "info registers"})
            for line in registers.splitlines():
                if line.startswith(("RIP=", "EIP=", "CS =", "CR0=")):
                    print("BBHYPER_ROLLING_LAB_GUEST_REGISTER", line, flush=True)
            screenshot = runtime / "rolling-ci-boot.ppm"
            try:
                qmp_command(channel, "screendump", {"filename": str(screenshot)})
                encoded = base64.b64encode(gzip.compress(screenshot.read_bytes())).decode()
                if len(encoded) <= 32768:
                    for offset in range(0, len(encoded), 1200):
                        print(f"BBHYPER_ROLLING_LAB_GUEST_SCREEN {offset // 1200:03d} "
                              f"{encoded[offset:offset + 1200]}", flush=True)
            finally:
                screenshot.unlink(missing_ok=True)
except (OSError, ValueError, EOFError) as exc:
    print(f"Guest QMP diagnostics unavailable: {exc}", flush=True)

try:
    end = time.monotonic() + 4
    with socket.socket(socket.AF_UNIX) as serial:
        serial.settimeout(0.5)
        serial.connect(str(runtime / "serial.sock"))
        while time.monotonic() < end:
            try:
                data = serial.recv(4096)
            except TimeoutError:
                continue
            if not data:
                break
            print(data.decode(errors="replace"), end="")
except OSError as exc:
    print(f"Guest serial diagnostics unavailable: {exc}")
"""
    try:
        subprocess.run(acceptance["remote_python"](source.ssh, program, source.vm),
                       stdin=subprocess.DEVNULL, timeout=42, check=False)
    except (OSError, subprocess.TimeoutExpired) as exc:
        print(f"Source host diagnostics unavailable: {exc}", flush=True)


def confirm_guest(api, source, target, destination_pool, ssh_config, groups):
    try:
        for address in (GUEST_IP, SECONDARY_IP):
            wait_guest_ssh(address, ssh_config)
    except TimeoutError:
        report_guest_startup(api, source)
        raise
    with GuestWitness(GUEST_IP, source.vm, str(uuid4()), 12, ssh_config) as witness:
        witness.wait_next()
        require(witness.sequence >= 2, "The Linux guest did not acknowledge two durable writes")
    acceptance["rolling_inventory"](api, [source, target], source.vm, source.id)
    confirm_guest_adapters(api, source, groups)
    path = source.path + "/live-migration-destinations/" + target.id
    confirm_blocked_guest_uplink(api, source, target, path)
    candidate, _ = api.request(path)
    require(candidate["id"] == target.id and candidate["status"] == "migration_checks_confirmed"
            and candidate["diskPool"] == destination_pool,
            f"The Linux guest cannot migrate to the requested host and pool: {candidate.get('status')}")
    print("BBHYPER_ROLLING_LAB_GUEST_READY", source.vm, flush=True)


def confirm_blocked_guest_uplink(api, source, target, path):
    address = os.environ["BBHYPER_LAB_LAST"]
    require(address == "10.77.34.4" and target.ssh[-1] == address, "Uplink fault requires the disposable destination")
    port = observe_lab_uplink(api, target, address)
    name = port["device"]["interface"]
    require(re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}", name) and port["linkUp"] and port["binding"],
            "The dedicated test interface is not ready")
    root = acceptance["remote_python"]
    link = "import subprocess,sys; subprocess.run(['/usr/sbin/ip','link','set',sys.argv[1],sys.argv[2]], check=True)"
    try:
        subprocess.run(root(target.ssh, link, name, "down"), stdin=subprocess.DEVNULL, timeout=30, check=True)
        candidate, _ = api.request(path)
        require(candidate["id"] == target.id and candidate["status"] == "live_migration_guest_destination_uplink_unavailable"
                and not candidate.get("reviewRevision"), f"The unhealthy destination was not blocked: {candidate.get('status')}")
        acceptance["rolling_inventory"](api, [source, target], source.vm, source.id)
    finally:
        subprocess.run(root(target.ssh, link, name, "up"), stdin=subprocess.DEVNULL, timeout=30, check=True)
    proof = json.loads(shared_network_proof().read_text(encoding="ascii"))
    hosts = [source, target]
    addresses = ["10.77.34.3", address]
    groups, operations = proof["groups"], proof["uplinks"]
    confirm_lab_uplinks(api, hosts, addresses, groups, operations)
    print("BBHYPER_ROLLING_LAB_BLOCKED_UNHEALTHY_GUEST_UPLINK", flush=True)

    operation = connect_lab_uplink(api, target, address, groups[:1])
    try:
        port = observe_lab_uplink(api, target, address)
        require(port["linkUp"] and port.get("binding") == uplink_binding(operation, groups[:1]),
                "The primary VLAN must remain reachable on the destination uplink")
        confirm_shared_guest_network(api, hosts, groups)
        candidate, _ = api.request(path)
        require(candidate["id"] == target.id and candidate["status"] == "live_migration_guest_destination_uplink_unavailable"
                and not candidate.get("reviewRevision"), f"The absent secondary VLAN was not blocked: {candidate.get('status')}")
        acceptance["rolling_inventory"](api, hosts, source.vm, source.id)
        confirm_guest_adapters(api, source, groups)
    finally:
        operations[target.id] = connect_lab_uplink(api, target, address, groups)
    confirm_lab_uplinks(api, hosts, addresses, groups, operations)
    save_shared_network_proof(groups, operations)
    print("BBHYPER_ROLLING_LAB_BLOCKED_MISSING_SECONDARY_VLAN", SECONDARY_VLAN, flush=True)


def main(image):
    vm = str(UUID(os.environ["BBHYPER_LAB_GUEST_ID"]))
    config = Path(os.environ["BBHYPER_LAB_SSH_CONFIG"])
    addresses = [os.environ[f"BBHYPER_LAB_{role}"] for role in ("FIRST", "LAST")]
    hosts = [Host(address, str(UUID(os.environ[f"BBHYPER_LAB_{role}_HOST"])),
                  vm, os.environ[f"BBHYPER_LAB_{role}_POOL"], config)
             for role, address in zip(("FIRST", "LAST"), addresses, strict=True)]
    source, target = hosts
    api = lab["management"]()
    destination_pool = acceptance["confirm_hosts"](api, source, target)
    for host, address in zip(hosts, addresses, strict=True):
        prepare_migration_network(api, host, address)
    groups = prepare_shared_guest_network(api, hosts, addresses)
    create_linux_guest(api, hosts, addresses, image, groups)
    confirm_guest(api, source, target, destination_pool, config, groups)


if __name__ == "__main__":
    main(Path(sys.argv[1]))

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
GUEST_NETWORK = "Rolling guest lab"
GUEST_IP = "10.77.35.2"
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


def connect_lab_uplink(api, host, address, generation):
    root = f"/api/v1/hosts/{host.id}/network/uplinks"
    port = observe_lab_uplink(api, host, address)
    require(not port.get("binding") and not port.get("blocked"), f"The dedicated lab interface was unavailable on {address}")
    operation = str(uuid4())
    preview, _ = api.request(root + "/preview", 200, {
        "id": operation, "interface": port["device"]["interface"], "vlans": [VLAN],
    })
    require(preview["device"] == port["device"] and not preview.get("before")
            and preview["after"] == uplink_binding(operation, generation),
            f"Management preview did not match the dedicated port on {address}")
    request = {"id": operation, **preview}
    location = api.queue(root, request, "network.uplink.change", host.id)
    require(api.queue(root, request, "network.uplink.change", host.id) == location,
            f"Replaying the approved uplink changed its operation on {address}")
    job = api.await_job(location, 100)
    require(job["result"] == {"device": port["device"], "after": uplink_binding(operation, generation)}
            and "previewToken" not in job["request"], f"The uplink job returned the wrong receipt on {address}")
    return operation


def uplink_binding(operation, generation):
    return {"operation": operation, "groups": [{"vlan": VLAN, "generation": generation}]}


def prepare_migration_network(api, host, address):
    root = f"/api/v1/hosts/{host.id}/network"
    migration, _ = api.request(root + "/migration")
    endpoints = [entry for entry in migration["options"] if entry["address"] == address and entry["vlan"] == 0]
    require(len(endpoints) == 1, f"No unambiguous migration interface on {address}")
    api.request(root + "/migration", body={"endpoint": endpoints[0], "revision": migration["revision"]}, method="PUT")


def prepare_shared_guest_network(api, hosts, addresses):
    require(tuple(addresses) == ("10.77.34.3", "10.77.34.4"), "Guest network is limited to the two disposable compute hosts")
    # The outer harness connects both dedicated ports to the same isolated L2 segment.
    for host in hosts:
        api.refresh(host)
    root = "/api/v1/network/shared-port-groups"
    host_ids = sorted(host.id for host in hosts)
    operation = str(uuid4())
    preview, _ = api.request(root + "/preview", 200, {
        "id": operation, "hostIds": host_ids, "vlan": VLAN, "name": GUEST_NETWORK,
    })
    require(preview["clusterId"] == os.environ["BBHYPER_LAB_CLUSTER_ID"]
            and preview["vlan"] == VLAN and preview["name"] == GUEST_NETWORK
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
    confirm_shared_guest_network(api, hosts, generation)
    operations = {host.id: connect_lab_uplink(api, host, address, generation)
                  for host, address in zip(hosts, addresses, strict=True)}
    confirm_lab_uplinks(api, hosts, addresses, generation, operations)
    shared_network_proof().write_text(json.dumps({"generation": generation, "uplinks": operations}) + "\n", encoding="ascii")
    print("BBHYPER_ROLLING_LAB_SHARED_GUEST_NETWORK_READY", VLAN, flush=True)
    print("BBHYPER_ROLLING_LAB_MANAGED_UPLINKS_READY", VLAN, flush=True)
    return generation


def shared_network_proof():
    return Path(os.environ["BBHYPER_LAB_GUEST_DIR"]) / "shared-guest-network.json"


def confirm_lab_uplinks(api, hosts, addresses, generation, operations):
    require(set(operations) == {host.id for host in hosts}, "The test is missing one of its original uplink operations")
    for host, address in zip(hosts, addresses, strict=True):
        expected = uplink_binding(operations[host.id], generation)
        deadline = time.monotonic() + 15
        while True:
            observed = observe_lab_uplink(api, host, address)
            require(observed.get("binding") == expected and not observed.get("blocked"),
                    f"The approved trunk or VLAN generation changed on {address}")
            if observed["linkUp"]:
                break
            require(time.monotonic() < deadline, f"The approved physical port has no link on {address}")
            time.sleep(1)


def confirm_shared_guest_network(api, hosts, generation):
    for host in hosts:
        api.refresh(host)
    inventory, _ = api.request("/api/v1/inventory")
    for host in hosts:
        groups = [entry for item in inventory["hosts"] if item["id"] == host.id and item["status"] == "reachable"
                  for entry in item["capabilities"]["portGroups"] if entry["vlan"] == VLAN]
        require(groups == [{"vlan": VLAN, "name": GUEST_NETWORK, "generation": generation}],
                f"Management did not confirm the shared guest network on {host.id}")


def create_linux_guest(api, hosts, addresses, image, generation):
    source = hosts[0]
    info = json.loads(subprocess.check_output(
        ["qemu-img", "info", "--output=json", "-f", "qcow2", image], text=True, timeout=10,
    ))
    disk_gib, tail = divmod(info["virtual-size"], 1 << 30)
    require(not tail and 1 <= disk_gib <= 4 and not info.get("backing-filename"), "Unexpected Linux fixture size or backing image")
    request = {"id": source.vm, "name": f"bbh-rolling-test-{source.vm}", "vcpus": 1, "memoryMiB": 768,
               "diskGiB": disk_gib, "zfsPoolGuid": source.pool, "networkVlan": VLAN,
               "networkGeneration": generation, "guestAgentEnabled": True, "start": False}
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
    backup["verify_guest_backup"](api, source, addresses[0])
    admission["prove_reserve_and_start"](api, hosts, addresses, request)


def confirm_guest(api, source, target, destination_pool, ssh_config):
    ssh = acceptance["ssh_python"](GUEST_IP, timeout=2, config_file=ssh_config)
    deadline = time.monotonic() + 120
    while time.monotonic() < deadline:
        try:
            status = subprocess.run([*ssh, "sudo -n true"], stdin=subprocess.DEVNULL,
                                    capture_output=True, text=True, timeout=12, check=False)
        except subprocess.TimeoutExpired:
            continue
        if status.returncode == 0:
            break
        require("Host key verification failed" not in status.stderr, "The SSH guest host key did not match")
        time.sleep(1)
    else:
        raise TimeoutError("The SSH guest did not become available on its lab VLAN")
    with GuestWitness(GUEST_IP, source.vm, str(uuid4()), 12, ssh_config) as witness:
        witness.wait_next()
        require(witness.sequence >= 2, "The Linux guest did not acknowledge two durable writes")
    acceptance["rolling_inventory"](api, [source, target], source.vm, source.id)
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
    confirm_lab_uplinks(api, [source, target], ["10.77.34.3", address], proof["generation"], proof["uplinks"])
    print("BBHYPER_ROLLING_LAB_BLOCKED_UNHEALTHY_GUEST_UPLINK", flush=True)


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
    generation = prepare_shared_guest_network(api, hosts, addresses)
    create_linux_guest(api, hosts, addresses, image, generation)
    confirm_guest(api, source, target, destination_pool, config)


if __name__ == "__main__":
    main(Path(sys.argv[1]))

"""Start the disposable writing guest on the installed lab's source host."""

import hashlib
import json
import os
from pathlib import Path
import runpy
import shlex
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
require = acceptance["require"]
VLAN = 204
GUEST_NETWORK = "Rolling guest lab"
GUEST_IP = "10.77.35.2"


def connect_lab_uplink(address):
    mac = {"10.77.34.3": "52:54:00:bb:35:03", "10.77.34.4": "52:54:00:bb:35:04"}[address]
    script = """set -eu
test -f /etc/bbhyper/compute-only
iface=$(grep -lFx "$1" /sys/class/net/*/address)
iface=${iface%/address}
iface=${iface##*/}
ip link set "$iface" up
ovs-vsctl --timeout=5 --may-exist add-br bbhyper-sw0 -- \
    set Bridge bbhyper-sw0 external_ids:bbhyper-bridge=guest-v1 fail_mode=standalone -- \
    --may-exist add-port bbhyper-sw0 "$iface" -- \
    set Port "$iface" vlan_mode=trunk trunks="$2"
test "$(ovs-vsctl --timeout=5 get Interface "$iface" ofport)" -gt 0
"""
    lab["ssh"](address, shlex.join(["sudo", "-n", "sh", "-c", script, "sh", mac, str(VLAN)]))


def prepare_migration_network(api, host, address):
    root = f"/api/v1/hosts/{host.id}/network"
    migration, _ = api.request(root + "/migration")
    endpoints = [entry for entry in migration["options"] if entry["address"] == address and entry["vlan"] == 0]
    require(len(endpoints) == 1, f"No unambiguous migration interface on {address}")
    api.request(root + "/migration", body={"endpoint": endpoints[0], "revision": migration["revision"]}, method="PUT")


def prepare_shared_guest_network(api, hosts, addresses):
    source, target = hosts
    require(tuple(addresses) == ("10.77.34.3", "10.77.34.4"), "Guest network is limited to the two disposable compute hosts")
    root = f"/api/v1/hosts/{source.id}/network"
    group = {"id": str(uuid4()), "vlan": VLAN, "name": GUEST_NETWORK}
    preview, _ = api.request(root + "/port-groups/preview", 200, group)
    location = api.queue(root + "/port-groups", {**group, "switch": "bbhyper-sw0", "previewToken": preview["previewToken"]},
                         "network.portgroup.create", source.id)
    api.await_job(location, 60)

    # Both tagged uplinks join the same isolated L2 segment. Publish its
    # source definition verbatim on the peer so local VLAN reuse stays guarded.
    record_path = f"/etc/bbhyper/networks/{VLAN}.json"
    data = lab["ssh"](addresses[0], f"sudo -n cat {record_path}")
    record = json.loads(data)
    generation = hashlib.sha256(f"bbhyper-port-group:{group['id']}".encode()).hexdigest()
    require(record == {"vlan": VLAN, "name": GUEST_NETWORK, "generation": generation, "revision": generation},
            "The source did not publish the expected guest network identity")
    script = """set -eu
test "$(cat /etc/bbhyper/rolling-lab-role)" = compute
test "$(cat /etc/bbhyper/management-address)" = 10.77.34.4
record=$1
incoming=$(mktemp /etc/bbhyper/networks/.bbh-lab-portgroup.XXXXXXXX)
trap 'rm -f -- "$incoming"' EXIT
cat > "$incoming"
chmod 0644 "$incoming"
if [ -e "$record" ]; then
    cmp -s "$incoming" "$record"
else
    ln -- "$incoming" "$record"
fi
"""
    lab["ssh"](addresses[1], shlex.join(["sudo", "-n", "sh", "-c", script, "sh", record_path]), input=data + "\n")

    for host, address in zip(hosts, addresses, strict=True):
        connect_lab_uplink(address)
        api.refresh(host)
    inventory, _ = api.request("/api/v1/inventory")
    for host in (source, target):
        groups = [entry for item in inventory["hosts"] if item["id"] == host.id and item["status"] == "reachable"
                  for entry in item["capabilities"]["portGroups"] if entry["vlan"] == VLAN]
        require(groups == [{"vlan": VLAN, "name": GUEST_NETWORK, "generation": generation}],
                f"Management did not confirm the shared guest network on {host.id}")
    print("BBHYPER_ROLLING_LAB_SHARED_GUEST_NETWORK_READY", VLAN, flush=True)
    return generation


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
    candidate, _ = api.request(path)
    require(candidate["id"] == target.id and candidate["status"] == "migration_checks_confirmed"
            and candidate["diskPool"] == destination_pool,
            f"The Linux guest cannot migrate to the requested host and pool: {candidate.get('status')}")
    print("BBHYPER_ROLLING_LAB_GUEST_READY", source.vm, flush=True)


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

"""Enroll the two ISO-installed hosts in the isolated rolling-update fixture."""

import os
from pathlib import Path
import runpy
import shlex
import subprocess
import time
from urllib.parse import urlsplit
from uuid import UUID, uuid4


acceptance = runpy.run_path(str(Path(__file__).resolve().parents[1] / "live-migration-acceptance.py"))
Management = acceptance["Management"]
require = acceptance["require"]
ssh_python = acceptance["ssh_python"]


def ssh(address, command, *, input=None):
    args = ssh_python(address, config_file=os.environ["BBHYPER_LAB_SSH_CONFIG"])
    return subprocess.run([*args, command], input=input, stdout=subprocess.PIPE, text=True, timeout=65, check=True).stdout.strip()


def create_lab_cluster(controller, controller_id):
    # The host registration endpoints select existing placements. Seed just the
    # empty cluster in the already-disposable management database.
    query = f"""INSERT INTO host_clusters (organization_id, datacenter_id, name)
SELECT organization_id, datacenter_id, 'Rolling update lab'
FROM host_connections WHERE id = '{UUID(controller_id)}' RETURNING id;
"""
    return str(UUID(ssh(controller, "sudo -n runuser -u postgres -- psql -X -qtA -v ON_ERROR_STOP=1 -d bbhyper", input=query)))


def start_registration(api, address, datacenter, cluster):
    identity, version = ssh(address, "sudo -n cat /sys/class/dmi/id/product_uuid; /usr/lib/bbhyper/bbhyper-agent --version").splitlines()
    system_uuid = str(UUID(identity))
    require(UUID(system_uuid).int != 0, f"The disposable host {address} has no system identity")
    launch = str(uuid4())
    approval, _ = api.request(f"/api/v1/nodes/pxe/registrations/{launch}/pairing-code", 201, {
        "name": f"Rolling update lab {'destination' if address == os.environ.get('BBHYPER_LAB_LAST') else 'source'}",
        "address": address, "datacenterId": datacenter,
        "clusterId": cluster, "confirmed": True, "systemUuid": system_uuid, "version": version,
    })
    # Deliver the one-time registration code over pinned SSH on stdin.
    setup = """set -eu
umask 077
code=$(mktemp /run/bbh-lab-join.XXXXXXXX)
trap 'rm -f -- "$code"' EXIT
cat > "$code"
/usr/lib/bbhyper/bbhyper-release fetch-management-join --code-file "$code"
"""
    ssh(address, shlex.join(["sudo", "-n", "bash", "-c", setup]), input=approval["code"] + "\n")
    return launch, system_uuid, version


def wait_for_registration(api, address, request, cluster, pool):
    launch, system_uuid, version = request
    deadline = time.monotonic() + 100
    while time.monotonic() < deadline:
        statuses, _ = api.request("/api/v1/nodes/pxe/registrations")
        status = next((entry for entry in statuses if entry["launchId"] == launch), None)
        if status and status.get("enrolledAt") and status.get("hostStatus") == "reachable":
            break
        time.sleep(1)
    else:
        raise RuntimeError(f"Management did not enroll {address} within 100 seconds")
    require(status["clusterId"] == cluster and status["systemUuid"] == system_uuid and status["version"] == version,
            f"Registration of {address} reported an unexpected placement or identity")
    host_id = str(UUID(status["hostId"]))
    api.request(f"/api/v1/hosts/{host_id}/refresh", 204, method="POST")
    inventory, _ = api.request("/api/v1/inventory")
    host = next((entry for entry in inventory["hosts"] if entry["id"] == host_id), None)
    require(host and host["clusterId"] == cluster and host["status"] == "reachable" and host["version"] == version
            and urlsplit(host["endpoint"]).hostname == address, f"Management inventory does not identify {address}")
    capabilities = host["capabilities"]
    require(capabilities["installationRole"] == "compute" and capabilities["kvmDevice"]
            and any(entry.get("guid") == pool and entry["health"] == "ONLINE"
                    for entry in capabilities["zfs"]["pools"]), f"Management did not confirm KVM and the lab pool on {address}")
    ssh(address, "for attempt in $(seq 1 15); do "
        "if sudo -n test -s /etc/bbhyper-agent/managed/enrolled.json && "
        "sudo -n test ! -e /etc/bbhyper/management-join.json; then exit 0; fi; sleep 1; done; exit 1")
    return host_id


def wait_for_smart_inventory(api, host_ids):
    expected_serials = {"bbh-lab-system", "bbh-lab-pool-a", "bbh-lab-pool-b"}
    deadline = time.monotonic() + 90
    observed = {}
    while time.monotonic() < deadline:
        for host_id in host_ids:
            api.request(f"/api/v1/hosts/{host_id}/refresh", 204, method="POST")
        inventory, _ = api.request("/api/v1/hardware/disks")
        observed = {row["hostId"]: [(disk.get("serial"), disk.get("smartPassed")) for disk in row["devices"]]
                    for row in inventory if row["hostId"] in host_ids and not row["stale"]}
        if all(len(disks) == len(expected_serials)
               and {serial for serial, passed in disks if passed is True} == expected_serials
               for disks in (observed.get(host_id, []) for host_id in host_ids)):
            return
        time.sleep(2)
    raise RuntimeError(f"Management did not report all three expected healthy SMART devices on each host: {observed}")


def management(*, setup_installer_account=False):
    origin = os.environ["BBHYPER_LAB_ORIGIN"]
    if setup_installer_account:
        controller = urlsplit(origin).hostname
        require(controller == "10.77.34.2", "Initial account setup is limited to the disposable controller")
        require(ssh(controller, "sudo -n cat /etc/bbhyper/rolling-lab-role") == "all-in-one",
                "Expected the disposable management installation")
    return Management(origin, os.environ["BBHYPER_LAB_CA"], os.environ["BBHYPER_LAB_USER"],
                      Path(os.environ["BBHYPER_LAB_PASSWORD_FILE"]).read_text().strip(),
                      setup_installer_account=setup_installer_account)


def main():
    api = management(setup_installer_account=True)
    inventory, _ = api.request("/api/v1/inventory")
    require(len(inventory["hosts"]) == 1, "The isolated management must start with just its local host")
    controller = inventory["hosts"][0]
    require(controller["status"] == "reachable" and controller["capabilities"]["installationRole"] == "all-in-one"
            and controller["clusterId"] is None, "The management host is not standalone and reachable")
    cluster = create_lab_cluster(urlsplit(api.origin).hostname, controller["id"])
    datacenter = str(UUID(controller["datacenterId"]))
    members = [(os.environ[f"BBHYPER_LAB_{role}"], os.environ[f"BBHYPER_LAB_{role}_POOL"]) for role in ("FIRST", "LAST")]
    requests = [start_registration(api, address, datacenter, cluster) for address, _ in members]
    require(requests[0][1] != requests[1][1], "Disposable hosts must have distinct system UUIDs")
    host_ids = [wait_for_registration(api, address, request, cluster, pool)
                for (address, pool), request in zip(members, requests, strict=True)]
    require(len(set(host_ids + [controller["id"]])) == 3, "Management did not enroll three distinct hosts")
    wait_for_smart_inventory(api, host_ids)
    print(cluster, *host_ids)


if __name__ == "__main__":
    main()

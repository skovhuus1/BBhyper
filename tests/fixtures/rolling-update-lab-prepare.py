"""Prepare a signed update and optionally exercise a two-host rollout."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import runpy
import shlex
import subprocess
import tarfile
from tempfile import TemporaryFile
from types import SimpleNamespace
from urllib.parse import urlsplit
from uuid import UUID, uuid4


lab = runpy.run_path(str(Path(__file__).with_name("rolling-update-lab-enroll.py")))
quorum = runpy.run_path(str(Path(__file__).with_name("rolling-update-lab-quorum.py")))
guest = runpy.run_path(str(Path(__file__).with_name("rolling-update-lab-guest.py")))
require = lab["require"]
CHANNEL = "development"
TRUST = "/etc/bbhyper/update-keys/bbh-rolling-lab.pem"
MANIFEST = "release-manifest.json"
FILES = (MANIFEST, "release-manifest.sig", "bbhyper-update-amd64.tar.zst", "lab-trust.pem")
KERNEL_ERROR = "update_health_kernel_unconfirmed"


def install_node_trust(address, key):
    script = """set -eu
test -f /etc/bbhyper/compute-only
test "$(cat /etc/bbhyper/rolling-lab-role)" = compute
umask 077
key=$(mktemp /run/bbh-rolling-trust.XXXXXXXX)
trap 'rm -f -- "$key"' EXIT
cat > "$key"
install -d -m 0755 /etc/bbhyper/update-keys
install -m 0644 "$key" "$1"
systemctl restart bbh-agent.service
"""
    lab["ssh"](address, shlex.join(["sudo", "-n", "sh", "-c", script, "sh", TRUST]), input=key)


def import_package(controller, directory):
    script = """set -eu
test ! -e /etc/bbhyper/compute-only
test "$(cat /etc/bbhyper/rolling-lab-role)" = all-in-one
umask 077
incoming=$(mktemp -d /var/tmp/bbh-rolling-incoming.XXXXXXXX)
trap 'rm -rf -- "$incoming"' EXIT
tar --no-same-owner --no-same-permissions -xf - -C "$incoming" \
    release-manifest.json release-manifest.sig bbhyper-update-amd64.tar.zst lab-trust.pem
install -d -m 0755 /etc/bbhyper/update-keys
install -m 0644 "$incoming/lab-trust.pem" "$1"
chown -R bbhyper:bbhyper "$incoming"
runuser -u bbhyper -- /usr/lib/bbhyper/bbhyper-release stage --directory "$incoming" \
    --channel development --public-key "$1"
systemctl restart bbh-manager.service
"""
    ssh = lab["ssh_python"](controller, config_file=os.environ["BBHYPER_LAB_SSH_CONFIG"])
    with TemporaryFile() as transfer:
        with tarfile.open(fileobj=transfer, mode="w") as archive:
            for name in FILES:
                file = directory / name
                require(file.is_file() and not file.is_symlink(), f"Missing or invalid package file {name}")
                archive.add(file, arcname=name)
        transfer.seek(0)
        result = subprocess.check_output(
            [*ssh, shlex.join(["sudo", "-n", "sh", "-c", script, "sh", TRUST])],
            stdin=transfer, text=True, timeout=160,
        )
    return json.loads(result)


def update_job(api, endpoint, kind, host, body):
    operation = str(uuid4())
    job, _ = api.request(endpoint, 202, {**body, "jobId": operation})
    require(job["id"] == operation and job["kind"] == kind and job["hostId"] == host,
            f"Unexpected receipt for {kind} on {host}")
    completed = api.await_job("/api/v1/jobs/" + operation, 180)
    require(completed["id"] == operation and completed["kind"] == kind and completed["hostId"] == host,
            f"Unexpected completed job for {kind} on {host}")
    return completed


def prepare(api, host, manifest, installed, version):
    api.request(f"/api/v1/hosts/{host}/refresh", 204, method="POST")
    delivered = update_job(api, "/api/v1/updates/distribute", "update.deliver", host, {
        "hostId": host, "channel": CHANNEL, "manifestId": manifest,
    })
    require(delivered["result"]["id"] == manifest and delivered["result"]["manifest"]["version"] == version,
            f"Wrong signed update delivered to {host}")
    planned = update_job(api, f"/api/v1/updates/distributions/{delivered['id']}/plan", "update.plan", host, {})
    preview = planned["result"]
    require(preview["manifestId"] == manifest and preview["channel"] == CHANNEL
            and preview["installedVersion"] == installed and preview["version"] == version
            and not preview.get("reviewConfig"), f"Unexpected update plan for {host}")
    prepared = update_job(api, f"/api/v1/updates/plans/{planned['id']}/prepare",
                          "update.prepare", host, {})["result"]
    require(prepared.get("prepared") is True and prepared["planId"] == preview["planId"]
            and prepared["manifestId"] == manifest and prepared["channel"] == CHANNEL
            and prepared["installedVersion"] == installed and prepared["version"] == version
            and not prepared.get("reviewConfig"),
            f"Preparation changed the reviewed plan for {host}")


def arm_kernel_fault(address):
    require(address == "10.77.34.4", "The kernel fault must run on the disposable destination")
    script = r"""set -eu
test -f /etc/bbhyper/compute-only
test "$(cat /etc/bbhyper/rolling-lab-role)" = compute
test -s /etc/bbhyper/quorum/member.json
kernel=$(uname -r)
case "$kernel" in ''|*[!a-zA-Z0-9._+-]*) exit 1 ;; esac
initramfs=/boot/initrd.img-$kernel
test -s "$initramfs"
dropin=/etc/systemd/system/bbh-agent.service.d/90-bbh-rolling-lab-kernel.conf
test ! -e "$dropin"
install -d -m 0755 "$(dirname "$dropin")"
printf '[Service]\nInaccessiblePaths=%s\n' "$initramfs" > "$dropin"
printf '%s\n' "$initramfs"
"""
    # Leave the running agent and the boot files intact. Systemd reads this
    # drop-in when the destination starts its agent on the next boot.
    return lab["ssh"](address, shlex.join(["sudo", "-n", "sh", "-c", script]))


def verify_kernel_fault(address, initramfs):
    script = """set -eu
test -s "$1"
test "$1" = "/boot/initrd.img-$(uname -r)"
pid=$(systemctl show --property=MainPID --value bbh-agent.service)
test "$pid" -gt 1
test -e "/proc/$pid/root/boot/vmlinuz-$(uname -r)"
test ! -s "/proc/$pid/root$1"
"""
    lab["ssh"](address, shlex.join(["sudo", "-n", "sh", "-c", script, "sh", initramfs]))


def run_rollout(api, members, manifest, expect_kernel_failure):
    acceptance = lab["acceptance"]
    cluster = str(UUID(os.environ["BBHYPER_LAB_CLUSTER_ID"]))
    vm = str(UUID(os.environ["BBHYPER_LAB_GUEST_ID"]))
    config = Path(os.environ["BBHYPER_LAB_SSH_CONFIG"])
    hosts = [acceptance["Host"](address, host, vm, os.environ[f"BBHYPER_LAB_{role}_POOL"], config)
             for (address, host), role in zip(members, ("FIRST", "LAST"), strict=True)]
    destination = members[-1][0]
    scoped_initramfs = arm_kernel_fault(destination) if expect_kernel_failure else None
    args = SimpleNamespace(cluster=cluster, manifest=manifest, channel=CHANNEL, ssh_config=config,
                           guest_ssh=os.environ["BBHYPER_LAB_GUEST_SSH"], guest_max_gap=30,
                           timeout=360, expect_health_error=KERNEL_ERROR if expect_kernel_failure else None)
    with acceptance["GuestWitness"](guest["SECONDARY_IP"], vm, str(uuid4()), args.guest_max_gap, config) as secondary:
        acceptance["run_rolling"](args, api, *hosts, str(uuid4()))
        secondary.wait_next()
    network = json.loads(guest["shared_network_proof"]().read_text(encoding="ascii"))
    guest["confirm_shared_guest_network"](api, hosts, network["groups"])
    guest["confirm_lab_uplinks"](api, hosts, [address for address, _ in members], network["groups"], network["uplinks"])
    guest["confirm_guest_adapters"](api, hosts[0 if expect_kernel_failure else 1], network["groups"])
    require(secondary.sequence >= 3, "Too few writes were acknowledged on the secondary VLAN")
    print("BBHYPER_ROLLING_LAB_SECONDARY_GUEST_WRITES_OK", secondary.boot, secondary.sequence,
          round(secondary.largest_gap * 1000), flush=True)
    print("BBHYPER_ROLLING_LAB_SHARED_GUEST_NETWORK_PERSISTED", flush=True)
    print("BBHYPER_ROLLING_LAB_MANAGED_UPLINKS_PERSISTED", flush=True)
    if expect_kernel_failure:
        verify_kernel_fault(destination, scoped_initramfs)
        print("BBHYPER_ROLLING_LAB_UPDATE_STOPPED", manifest, KERNEL_ERROR, flush=True)
    else:
        print("BBHYPER_ROLLING_LAB_UPDATE_APPLIED", manifest, flush=True)


def main(directory, apply, expect_kernel_failure):
    payload = (directory / MANIFEST).read_bytes()
    release = json.loads(payload)
    manifest = hashlib.sha256(payload).hexdigest()
    require(release["channel"] == CHANNEL, "Expected a development update")
    origin = urlsplit(os.environ["BBHYPER_LAB_ORIGIN"])
    require(origin.hostname == "10.77.34.2", "The update can be imported only into the isolated lab")
    members = [(os.environ[f"BBHYPER_LAB_{role}"], str(UUID(os.environ[f"BBHYPER_LAB_{role}_HOST"])))
               for role in ("FIRST", "LAST")]
    require({address for address, _ in members} == {"10.77.34.3", "10.77.34.4"}, "Unexpected compute hosts")
    key = (directory / "lab-trust.pem").read_text()
    for address, _ in members:
        install_node_trust(address, key)
    staged = import_package(origin.hostname, directory)
    require(staged["id"] == manifest and staged["manifest"] == release, "Wrong cached signed update")
    api = quorum["wait_until"](quorum["management_ready"], "The management API did not restart with update trust")
    status, _ = api.request("/api/v1/updates")
    require(status["distributionReady"], "Management did not load the lab's public key")
    for _, host in members:
        prepare(api, host, manifest, status["installedVersion"], release["version"])
    print("BBHYPER_ROLLING_LAB_UPDATE_PREPARED", manifest, flush=True)
    if apply or expect_kernel_failure:
        run_rollout(api, members, manifest, expect_kernel_failure)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--apply", action="store_true", help="Run the authorized two-host lab update")
    mode.add_argument("--expect-kernel-failure", action="store_true",
                      help="Run the update and verify that a controlled kernel check failure stops it")
    args = parser.parse_args()
    main(args.directory, args.apply, args.expect_kernel_failure)

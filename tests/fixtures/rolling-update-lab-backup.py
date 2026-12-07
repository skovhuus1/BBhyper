"""Verify an isolated restore of the rolling lab's guest before it starts."""

from contextlib import suppress
import json
import os
import re
import runpy
import shlex
import subprocess
import sys
from pathlib import Path
from uuid import UUID, uuid4


lab = runpy.run_path(str(Path(__file__).with_name("rolling-update-lab-enroll.py")))
require = lab["require"]
guest_fixture = runpy.run_path(str(Path(__file__).resolve().parents[1] / "build-rolling-guest.py"))
RESTORE_PROBE = """grep -Fxq 'ID=debian' /etc/os-release || exit 10
attempt=0
until test "$(/usr/sbin/ip -o -4 addr show scope global | awk '{print $4}')" = "$1"; do
    attempt=$((attempt + 1))
    test "$attempt" -le 15 || exit 11
    sleep 1
done
device=$(/usr/sbin/ip -o -4 addr show scope global | awk -v address="$1" '$4 == address {print $2}')
expected_mac=$(/usr/bin/python3 - <<'PY'
from hashlib import sha256
from pathlib import Path
from uuid import UUID

vm_id = UUID(Path('/sys/class/dmi/id/product_uuid').read_text().strip())
digest = sha256(f'bbhyper-mac:{vm_id}'.encode()).digest()
print((bytes([2]) + digest[:5]).hex(':'))
PY
)
test "$(cat "/sys/class/net/$device/address")" = "$expected_mac" || exit 14
test -z "$(/usr/sbin/ip -4 route show default)" || exit 12
shift
for ethernet in /sys/class/net/*/address; do
    if test -f "$ethernet"; then
        read -r mac < "$ethernet"
        for source_mac; do
            test "$mac" != "$source_mac" || exit 13
        done
    fi
done
"""


def register_repository(address, repository):
    script = """set -eu
test "$(cat /etc/bbhyper/rolling-lab-role)" = compute
directory=/var/lib/bbhyper/bbh-rolling-backups
install -d -m 0700 "$directory"
compute=/usr/lib/bbhyper/bbhyper-compute
"$compute" backup init --repository "$directory"
"$compute" backup register --repository "$directory" --id "$1" --name 'Rolling update lab'
"""
    lab["ssh"](address, shlex.join(["sudo", "-n", "sh", "-c", script, "sh", repository]))


def complete_backup_job(api, endpoint, kind, host, operation, body):
    job, _ = api.request(endpoint, 202, {**body, "id": operation})
    require(job["id"] == operation and job["kind"] == kind and job["hostId"] == host,
            f"The {kind} receipt does not identify the expected host and operation")
    return api.await_job("/api/v1/jobs/" + operation, 300)["result"]


def create_guest_backup(api, source, address):
    repository, point = (str(uuid4()) for _ in range(2))
    register_repository(address, repository)
    api.refresh(source)
    root = f"/api/v1/hosts/{source.id}"
    sources, _ = api.request(root + "/backup-source-vms")
    available = [entry for entry in sources if entry["id"] == source.vm]
    require(len(available) == 1 and re.fullmatch(r"[a-f0-9]{64}", available[0]["revision"]),
            "The lab VM is missing from the stopped backup sources")
    location = f"{root}/backup-repositories/{repository}"
    created = complete_backup_job(api, location + "/creations", "backup.create", source.id, point,
                                  {"vmId": source.vm, "revision": available[0]["revision"]})
    digest = created["manifestSha256"]
    require(created["repositoryId"] == repository and created["pointId"] == point
            and created["vmId"] == source.vm and re.fullmatch(r"[a-f0-9]{64}", digest)
            and created["virtualBytes"] > 0 and created["storedBytes"] > 0,
            "The backup did not produce the expected recoverable guest disk")
    proof = Path(os.environ["BBHYPER_LAB_GUEST_DIR"]) / "backup-point.json"
    proof.write_text(json.dumps({"repository": repository, "point": point, "digest": digest}), encoding="ascii")


def verify_guest_backup(api, source, address):
    proof = Path(os.environ["BBHYPER_LAB_GUEST_DIR"]) / "backup-point.json"
    saved = json.loads(proof.read_text(encoding="ascii"))
    repository, point = (str(UUID(saved[key])) for key in ("repository", "point"))
    digest = saved["digest"]
    require(re.fullmatch(r"[a-f0-9]{64}", digest), "The recorded backup digest is invalid")
    check = str(uuid4())
    api.refresh(source)
    location = f"/api/v1/hosts/{source.id}/backup-repositories/{repository}"
    point_url = f"{location}/points/{point}"
    try:
        report = complete_backup_job(api, point_url + "/checks", "backup.check", source.id, check, {
            "manifestSha256": digest, "timeoutSeconds": 150,
            "application": "/bin/sh", "arguments": [
                "-ec", RESTORE_PROBE, "bbh-restore-probe",
                guest_fixture["RESTORE_IP"], guest_fixture["guest_mac"](source.vm), guest_fixture["guest_mac"](source.vm, 1),
            ],
        })
    except (RuntimeError, TimeoutError):
        with suppress(RuntimeError, TimeoutError):
            results, _ = api.request(point_url + "/test-results")
            for entry in results["reports"]:
                if entry["id"] == check:
                    phases = ("integrityVerified", "bootVerified", "guestAgentVerified",
                              "applicationHealthStatus", "cleanupCompleted", "errorCode")
                    print("BBHYPER_ROLLING_LAB_RESTORE_PHASES",
                          {phase: entry.get(phase) for phase in phases}, file=sys.stderr, flush=True)
        with suppress(subprocess.SubprocessError):
            unit = f"bbhyper-backup-check@{check}.service"
            log = lab["ssh"](address, shlex.join(["sudo", "-n", "journalctl", "--no-pager", "-u", unit, "-n", "28"]))
            print(log, file=sys.stderr, flush=True)
        raise
    test_vm = str(UUID(report["testVmId"]))
    require(report["id"] == check and report["recoveryPointId"] == point and report["manifestSha256"] == digest
            and test_vm not in (source.vm, check) and not report.get("errorCode"),
            "The isolated restore result does not identify the recovery point")
    checks = ("backupCompleted", "integrityVerified", "bootVerified", "guestAgentVerified",
              "restoreTested", "cleanupCompleted")
    require(all(report.get(field) is True for field in checks) and report["applicationHealthStatus"] == "passed",
            "The restored test VM did not boot, verify its isolated Debian network or clean up")
    points, _ = api.request(location + "/points")
    require(points["repositoryId"] == repository and any(
        entry["id"] == point and entry["vmId"] == source.vm and entry["manifestSha256"] == digest
        for entry in points["points"]
    ), "The backup catalog did not publish the verified recovery point")
    results, _ = api.request(point_url + "/test-results")
    require(results["repositoryId"] == repository and results["pointId"] == point and any(
        result["id"] == check and all(result.get(field) is True for field in checks)
        and result["applicationHealthStatus"] == "passed" and not result["failed"]
        for result in results["reports"]
    ), "The backup catalog did not publish the matching restore check")
    print("BBHYPER_ROLLING_LAB_BACKUP_RESTORED", source.vm, point, check, flush=True)


if __name__ == "__main__":
    address = os.environ["BBHYPER_LAB_FIRST"]
    require(address == "10.77.34.3", "The restore check requires the disposable source host")
    source = lab["acceptance"]["Host"](
        address, str(UUID(os.environ["BBHYPER_LAB_FIRST_HOST"])), str(UUID(os.environ["BBHYPER_LAB_GUEST_ID"])),
        os.environ["BBHYPER_LAB_FIRST_POOL"], Path(os.environ["BBHYPER_LAB_SSH_CONFIG"]),
    )
    verify_guest_backup(lab["management"](), source, address)

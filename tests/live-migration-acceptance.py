"""Verify live migration and host evacuation on two enrolled disposable BBHyper hosts."""

import argparse
import base64
import contextlib
from datetime import datetime
from getpass import getpass
import http.cookiejar
import json
from pathlib import Path
import re
import secrets
import shlex
import ssl
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid


ROOT = Path(__file__).resolve().parents[1]
HOST_HELPER = (ROOT / "tests/fixtures/live-migration-host.py").read_text(encoding="utf-8")
DISK_PHASES = ["reserved", "source-prepared", "disk-reserved", "destination-prepared", "certified",
               "disk-offered", "disk-synchronized", "transfer-queued", "cutover", "continued",
               "disk-finalized", "ownership-committed", "completed"]
DESTINATION_WRITES = [193, 194, 195, 196]


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class ManagementError(RuntimeError):
    def __init__(self, status, message):
        self.status = status
        super().__init__(message)


class Management:
    def __init__(self, origin, ca_file, user, password):
        parsed = urllib.parse.urlsplit(origin)
        require(parsed.scheme == "https" and parsed.hostname and not parsed.username and not parsed.password
                and parsed.path in ("", "/") and not parsed.query and not parsed.fragment,
                "--origin must be an HTTPS origin")
        self.origin = origin.rstrip("/")
        self.csrf = None
        self.opener = urllib.request.build_opener(
            NoRedirect(),
            urllib.request.ProxyHandler({}),
            urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=ca_file)),
            urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),
        )
        self.request("/api/v1/login", 204, {"username": user, "password": password})
        session, _ = self.request("/api/v1/session")
        self.csrf = session["csrfToken"]

    def refresh(self, host):
        self.request(f"/api/v1/hosts/{host.id}/refresh", 204, method="POST")

    def request(self, path, status=200, body=None, *, method=None):
        headers = {"Accept": "application/json"}
        if body is not None or method == "POST":
            headers["Origin"] = self.origin
            if self.csrf:
                headers["X-CSRF-Token"] = self.csrf
        if body is not None:
            headers["Content-Type"] = "application/json"
        request = urllib.request.Request(
            self.origin + path, headers=headers, method=method,
            data=None if body is None else json.dumps(body).encode(),
        )
        try:
            response = self.opener.open(request, timeout=60)
        except urllib.error.HTTPError as error:
            payload = error.read(4096)
            code = json.loads(payload).get("code") if error.headers.get_content_type() == "application/json" else None
            raise ManagementError(error.code, f"{request.method} {path}: HTTP {error.code} ({code or error.reason})") from None
        with response:
            require(response.status == status, f"{request.method} {path}: unexpected HTTP {response.status}")
            return (json.load(response) if status != 204 else None), response.headers

    def queue(self, path, body, kind, host):
        operation = body.get("id") or body["operationId"]
        try:
            job, headers = self.request(path, 202, body)
        except (urllib.error.URLError, TimeoutError, ConnectionError) as error:
            if isinstance(getattr(error, "reason", None), ssl.SSLError):
                raise
            job, headers = self.request(path, 202, body)
        location = f"/api/v1/jobs/{operation}"
        require(headers.get("Location") == location and job["id"] == operation
                and job["kind"] == kind and job["hostId"] == host, "Incorrect job receipt")
        return location

    def await_job(self, location, timeout, observe=None, *, during_restart=False):
        deadline = time.monotonic() + timeout
        previous = None
        while time.monotonic() < deadline:
            if observe:
                observe()
            try:
                job, _ = self.request(location)
            except ManagementError as error:
                if not during_restart or error.status not in (502, 503, 504):
                    raise
                time.sleep(1)
                continue
            except (urllib.error.URLError, TimeoutError, ConnectionError) as error:
                if not during_restart or isinstance(getattr(error, "reason", error), ssl.SSLError):
                    raise
                time.sleep(1)
                continue
            state = (job["status"], job.get("phase"), job.get("errorCode"))
            if state != previous:
                print(f"{job['kind']} {location.rsplit('/', 1)[-1]}: " + " / ".join(part for part in state if part), flush=True)
                previous = state
            if state[0] == "completed":
                return job
            require(state[0] in ("queued", "running", "retrying"), f"Job ended with {state}")
            time.sleep(0.5)
        raise TimeoutError(f"Job did not finish in time: {location}")


class Host:
    def __init__(self, target, host_id, vm, pool):
        require(re.fullmatch(r"(?:[a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9][a-zA-Z0-9_.:-]*", target),
                "Provide an SSH host, alias or user@host")
        self.ssh = ["ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
                    "-o", "ConnectTimeout=8", "-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=2", target]
        self.id = host_id
        self.vm = vm
        self.pool = pool
        self.path = f"/api/v1/hosts/{host_id}/vms/{vm}"
        self.identity = None

    def invocation(self, action, **options):
        arguments = json.dumps({"action": action, "vm": self.vm, "pool": self.pool, **options})
        command = shlex.join(["python3", "-u", "-c", HOST_HELPER, arguments])
        return [*self.ssh, f'set -- {command}; if [ "$(id -u)" -eq 0 ]; then exec "$@"; else exec sudo -n "$@"; fi']

    def call(self, action, *, expected_identity=None, **options):
        try:
            output = subprocess.check_output(
                self.invocation(action, **options), stdin=subprocess.DEVNULL, text=True, timeout=55,
            )
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as error:
            raise RuntimeError(f"SSH {action} failed on host {self.id}: {type(error).__name__}") from None
        result = json.loads(output)
        expected = expected_identity or self.identity
        if expected:
            require(result["identity"] == expected, f"Host {self.id} rebooted or changed identity")
        return result


class Workload:
    def __init__(self, stack, host, role, timeout):
        self.process = subprocess.Popen(
            host.invocation("workload", role=role, timeout=timeout),
            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, text=True,
        )
        self.events = []
        self.error = None
        self.thread = threading.Thread(target=self.read, daemon=True)
        self.thread.start()
        stack.callback(self.close)

    def read(self):
        try:
            for line in self.process.stdout:
                event = json.loads(line)
                self.events.append((event["event"], event["value"], time.monotonic()))
        except (KeyError, ValueError) as error:
            self.error = error

    def close(self):
        if self.process.poll() is None:
            self.process.terminate()
            try:
                self.process.wait(timeout=3)
            except subprocess.TimeoutExpired:
                self.process.kill()
                self.process.wait()
        self.thread.join(timeout=3)
        self.process.stdout.close()

    def watch(self):
        require(self.error is None, "SSH guest workload returned invalid data")
        require(self.process.poll() in (None, 0), "SSH guest workload failed")

    def wait(self):
        try:
            self.process.wait(timeout=15)
        except subprocess.TimeoutExpired:
            raise TimeoutError("SSH guest workload did not close") from None
        self.thread.join(timeout=3)
        require(not self.thread.is_alive(), "SSH guest workload output did not close")
        self.watch()
        return self.events


def build_boot_sector():
    with tempfile.TemporaryDirectory() as scratch:
        obj, image = Path(scratch) / "guest.o", Path(scratch) / "guest.bin"
        subprocess.run(["as", "--32", "-o", obj, ROOT / "compute-engine/testdata/live-disk-guest.s"], check=True, timeout=10)
        subprocess.run(["ld", "-m", "elf_i386", "-Ttext", "0x7c00", "--oformat", "binary", "-o", image, obj],
                       check=True, timeout=10)
        data = image.read_bytes()
    require(len(data) == 512 and data[-2:] == b"\x55\xaa", "Invalid boot sector compilation")
    return base64.b64encode(data).decode("ascii")


def confirm_hosts(api, source, target):
    for host in (source, target):
        api.refresh(host)
    inventory, _ = api.request("/api/v1/inventory")
    pools = []
    for host in (source, target):
        remote = host.call("preflight")
        connections = [entry for entry in inventory["hosts"] if entry["id"] == host.id]
        resources = [entry for entry in inventory["resources"] if entry["kind"] == "host"
                     and entry["hostId"] == host.id and not entry["stale"]]
        require(len(connections) == 1 and connections[0]["status"] == "reachable"
                and len(resources) == 1 and resources[0]["externalId"] == remote["identity"]["nodeId"],
                f"SSH node does not match enrolled host {host.id}")
        host.identity = remote["identity"]
        pools.append(remote["poolName"])
    require(all(source.identity[key] != target.identity[key] for key in ("nodeId", "bootId")),
            "Source and destination must be separate running BBHyper systems")
    return pools[1]


def confirm_registration(api, source, timeout):
    path = source.path + "/ownership-registration"
    view, _ = api.request(path)
    require(view["status"] == "ready", f"Registration unavailable: {view['status']}")
    location = api.queue(path, {"id": str(uuid.uuid4()), "revision": view["revision"]}, "vm.ownership.register", source.id)
    claim = api.await_job(location, timeout)["result"]
    require(claim["owner"] == source.identity and claim["vm"]["id"] == source.vm and claim["generation"] == 1,
            "The quorum did not assign initial ownership to the source boot")
    return claim


def restart_source(api, source, previous, seeded, timeout):
    operation = str(uuid.uuid4())
    old_boot = source.identity["bootId"]
    request = {"operationId": operation, "bootId": old_boot, "confirmed": True}
    print(f"Source restart job: {operation}", flush=True)
    location = api.queue(f"/api/v1/hosts/{source.id}/restart", request, "host.restart", source.id)
    result = api.await_job(location, timeout, during_restart=True)["result"]
    current = result.get("newBootId", "")
    require(result["state"] == "completed" and result["operationId"] == operation and result["bootId"] == old_boot
            and str(uuid.UUID(current)) == current and current != old_boot,
            "Management did not confirm a distinct source boot")
    expected = {"nodeId": source.identity["nodeId"], "bootId": current}
    still_stopped = source.call("disk", expected_identity=expected)
    require(still_stopped["unit"]["MainPID"] == "0" and still_stopped["ownership"] == previous
            and still_stopped["volume"] == seeded["volume"] and still_stopped["stamp"] == seeded["stamp"],
            "The host changed VM ownership or disk contents before Start VM")
    source.identity = expected
    return operation


def verify_migration(job, operation, claim, target):
    result = job["result"]
    phases = [event["detail"] for event in job["events"] if event["status"] == "live_migration_phase"]
    require(phases == DISK_PHASES, f"Incorrect separate-disk migration phases: {phases}")
    require(job["request"]["destinationHostId"] == target.id and job["request"]["disk"]["poolGuid"] == target.pool
            and result["handoffId"] == operation and result["ownership"] ==
            {"vm": claim["vm"], "owner": target.identity, "generation": claim["generation"] + 1},
            "Activation was not confirmed for the requested host, VM and ownership generation")
    return result


def verify_writes(source_events, destination_events, submitted):
    source_acks = [event for event in source_events if event[0] == "ack"]
    destination_acks = [event for event in destination_events if event[0] == "ack"]
    require(len(source_acks) >= 8 and source_acks[-1][2] > submitted and source_events[-1][0] == "interrupted",
            "No sustained source writes during the migration request or no source interruption")
    require([event[1] for event in destination_acks] == DESTINATION_WRITES and destination_events[0][0] == "continued",
            "Guest did not continue writing on the destination")
    latest = {source_acks[-1][1], source_events[-1][1]}
    require(destination_events[0][1] in latest and destination_acks[0][2] > source_acks[-1][2],
            "The destination lost guest RAM state or acknowledged a write before the final source acknowledgement")
    return latest, round((destination_acks[0][2] - source_acks[-1][2]) * 1000)


def create_guest(api, source, stamp, boot_sector, timeout):
    create = {"id": source.vm, "name": f"bbh-migration-test-{source.vm}", "vcpus": 1, "memoryMiB": 256,
              "diskGiB": 1, "zfsPoolGuid": source.pool, "start": False}
    api.await_job(api.queue(source.path.rsplit("/", 1)[0], create, "vm.create", source.id), timeout)
    seeded = source.call("seed", stamp=stamp, bootSector=boot_sector)
    require(seeded["stamp"] == stamp and seeded["write"] == 0, "The original disk was not seeded correctly")
    api.refresh(source)
    return seeded, confirm_registration(api, source, timeout)


def start_guest(api, source, timeout):
    api.refresh(source)
    power = {"id": str(uuid.uuid4()), "action": "start"}
    api.await_job(api.queue(source.path + "/power", power, "vm.power", source.id), timeout)
    started = source.call("disk")
    start = started["unit"]
    require(start["ActiveState"] == "active" and int(start["MainPID"]) > 0 and start["ControlGroup"]
            and re.fullmatch(r"[a-f0-9]{32}", start["InvocationID"]), "Source systemd invocation not found")
    return started


def wait_for_writes(senders):
    deadline = time.monotonic() + 30
    while any(sum(event[0] == "ack" for event in sender.events) < 8 for sender in senders):
        require(time.monotonic() < deadline, "A guest did not begin writing on the source")
        for sender in senders:
            sender.watch()
        time.sleep(0.05)


def require_separate_pool(api, source, target, target_pool_name):
    candidate, _ = api.request(source.path + "/live-migration-destinations/" + target.id)
    require(candidate["id"] == target.id and candidate["status"] == "migration_checks_confirmed"
            and candidate.get("diskPool") == target_pool_name
            and re.fullmatch(r"[a-f0-9]{64}", candidate.get("reviewRevision", "")),
            f"Destination inspection did not confirm the requested separate pool: {candidate}")
    return candidate["reviewRevision"]


def guest_move_evidence(api, source, target, seeded, started, job, claim, writes):
    operation = job["id"]
    result = verify_migration(job, operation, claim, target)
    possible_source_writes, observed_interruption_ms = writes
    fence = source.call("fence", group=started["unit"]["ControlGroup"])
    require(fence["empty"] and fence["unit"]["MainPID"] == "0"
            and fence["unit"]["ActiveState"] in ("inactive", "failed"), "The original source cgroup is still populated")
    old_disk, new_disk = source.call("disk"), target.call("disk")
    require(old_disk["volume"] == seeded["volume"] and new_disk["volume"]["poolGuid"] == target.pool
            and new_disk["volume"]["volumeGuid"] != old_disk["volume"]["volumeGuid"],
            "Shared or unexpected storage was used")
    require(old_disk["stamp"] == new_disk["stamp"] == seeded["stamp"] and old_disk["write"] in possible_source_writes
            and new_disk["write"] == DESTINATION_WRITES[-1], "OpenZFS disk content does not match the observed guest writes")
    require(new_disk["unit"]["ActiveState"] == "active" and new_disk["unit"]["InvocationID"] == result["invocation"]
            and new_disk["ownership"] == result["ownership"], "The activated destination binding changed")
    api.refresh(target)
    observed, _ = api.request(target.path + "/live-migration-destinations")
    require(not observed.get("sourceIssue"), f"Management did not observe the destination as the running owner: {observed}")
    return {"vmId": source.vm, "migrationId": operation, "sourceDisk": old_disk["volume"],
            "destinationDisk": new_disk["volume"], "ownership": result["ownership"],
            "observedWriteInterruptionMs": observed_interruption_ms}


def run(args, api, source, target, stamp, boot_sector, operation):
    target_pool_name = confirm_hosts(api, source, target)
    seeded, claim = create_guest(api, source, stamp, boot_sector, args.timeout)
    restart_operation = None
    if args.verify_source_restart:
        restart_operation = restart_source(api, source, claim, seeded, args.timeout)
    started = start_guest(api, source, args.timeout)
    if restart_operation:
        claim = {"vm": claim["vm"], "owner": source.identity, "generation": claim["generation"] + 1}
        require(started["ownership"] == claim and started["volume"] == seeded["volume"]
                and started["stamp"] == stamp, "Start VM did not acquire the new boot on the original system disk")

    with contextlib.ExitStack() as stack:
        sender = Workload(stack, source, "source", args.timeout + 180)
        wait_for_writes([sender])
        api.refresh(source)
        revision = require_separate_pool(api, source, target, target_pool_name)
        receiver = Workload(stack, target, "destination", args.timeout + 90)
        move = {"id": operation, "sourceHostId": source.id, "destinationHostId": target.id,
                "reviewRevision": revision}
        submitted = time.monotonic()
        location = api.queue(f"/api/v1/vms/{source.vm}/migrate", move, "vm.host.live_migrate", source.id)

        def watch():
            sender.watch()
            receiver.watch()

        job = api.await_job(location, args.timeout, watch)
        require(job["id"] == operation, "Management returned a different migration job")
        writes = verify_writes(sender.wait(), receiver.wait(), submitted)

    evidence = guest_move_evidence(api, source, target, seeded, started, job, claim, writes)
    print(json.dumps({**evidence, "sourceRestartId": restart_operation, "result": "passed"}), flush=True)


def reviewed_evacuations(preview, guest_ids, destination):
    workloads = preview["workloads"]
    require(not preview.get("unverified") and len(workloads) == len(guest_ids)
            and {workload["id"] for workload in workloads} == set(guest_ids), "Unexpected active or unknown workloads on the source")
    require(re.fullmatch(r"[a-f0-9]{64}", preview["revision"]), "Evacuation preview has no review revision")
    for workload in workloads:
        candidates = [host["id"] for host in workload.get("destinations", []) if host["status"] == "cluster_confirmed"]
        require(workload["kind"] == "vm" and workload["status"] == "evacuation_candidates" and candidates == [destination],
                f"The reviewed VM has an unexpected migration destination: {workload}")
    return [workload["id"] for workload in workloads]


def evacuation_children(api, parent, operation, order, source, target):
    result = parent["result"]
    moves = result["moves"]
    require(parent["id"] == operation and parent["kind"] == "host.evacuate" and parent["hostId"] == source
            and not result.get("blockers") and result["placementRevision"] == operation
            and [move["vmId"] for move in moves] == order
            and [vm["id"] for vm in parent["request"]["vms"]] == order,
            "The completed evacuation did not match the reviewed VMs and placement pause")
    children = {}
    previous_finish = None
    child_ids = set()
    for move in moves:
        operation_id = str(uuid.UUID(move["jobId"]))
        require(operation_id == move["jobId"] and operation_id not in child_ids and move["state"] == "completed"
                and move["destinationHostId"] == target, f"Unexpected evacuation move: {move}")
        job, _ = api.request(f"/api/v1/jobs/{operation_id}")
        require(job["id"] == operation_id and job["kind"] == "vm.host.live_migrate" and job["hostId"] == source
                and job["status"] == "completed" and job["request"]["vmId"] == move["vmId"],
                "The evacuation contains an invalid child migration")
        queued_at = datetime.fromisoformat(job["createdAt"].replace("Z", "+00:00"))
        finished_at = datetime.fromisoformat(job["finishedAt"].replace("Z", "+00:00"))
        require(queued_at.tzinfo is not None and finished_at.tzinfo is not None and queued_at <= finished_at
                and (previous_finish is None or previous_finish <= queued_at),
                "A later migration was queued before the previous migration finished")
        child_ids.add(operation_id)
        children[move["vmId"]] = job
        previous_finish = finished_at
    return children


def run_evacuation(args, api, guest_hosts, boot_sector, operation):
    first_source, first_target = guest_hosts[0]
    target_pool_name = confirm_hosts(api, first_source, first_target)
    root = f"/api/v1/hosts/{first_source.id}"
    placement, _ = api.request(root + "/placement")
    before, _ = api.request(root + "/evacuation")
    require(not placement["paused"] and not before["workloads"] and not before.get("unverified"),
            "Use a source with placement enabled, verified inventory and zero active guests")

    seeded_guests = {}
    for source, target in guest_hosts:
        source.identity = first_source.identity
        target.identity = first_target.identity
        if source is not first_source:
            source.call("preflight")
            target.call("preflight")
        seeded, claim = create_guest(api, source, secrets.token_hex(32), boot_sector, args.timeout)
        started = start_guest(api, source, args.timeout)
        seeded_guests[source.vm] = (seeded, claim, started)

    budget = len(guest_hosts) * args.timeout
    with contextlib.ExitStack() as stack:
        senders = {source.vm: Workload(stack, source, "source", budget + 180) for source, _ in guest_hosts}
        wait_for_writes(list(senders.values()))
        api.refresh(first_source)
        for source, target in guest_hosts:
            require_separate_pool(api, source, target, target_pool_name)
        preview, _ = api.request(root + "/evacuation")
        order = reviewed_evacuations(preview, seeded_guests, first_target.id)
        receivers = {target.vm: Workload(stack, target, "destination", budget + 90) for _, target in guest_hosts}
        submitted = time.monotonic()
        location = api.queue(root + "/evacuation", {"id": operation, "previewRevision": preview["revision"],
                                                     "placementRevision": placement["revision"]},
                             "host.evacuate", first_source.id)

        def watch():
            for worker in (*senders.values(), *receivers.values()):
                worker.watch()

        parent = api.await_job(location, budget, watch)
        children = evacuation_children(api, parent, operation, order, first_source.id, first_target.id)
        writes = {vm: verify_writes(senders[vm].wait(), receivers[vm].wait(), submitted) for vm in order}

    evidence = {}
    for source, target in guest_hosts:
        seeded, claim, started = seeded_guests[source.vm]
        evidence[source.vm] = guest_move_evidence(api, source, target, seeded, started, children[source.vm], claim, writes[source.vm])

    drained, _ = api.request(root + "/evacuation")
    paused, _ = api.request(root + "/placement")
    require(not drained["workloads"] and not drained.get("unverified")
            and paused == {"paused": True, "revision": operation},
            "The source did not remain empty with cluster placements paused")
    resume_id = str(uuid.uuid4())
    resumed, _ = api.request(root + "/placement", body={"id": resume_id, "revision": operation, "paused": False}, method="PUT")
    confirmed, _ = api.request(root + "/placement")
    require(resumed == confirmed == {"paused": False, "revision": resume_id}, "Cluster placement did not resume")
    print(json.dumps({"evacuationId": operation, "sourceHostId": first_source.id, "destinationHostId": first_target.id,
                      "placementResumeId": resume_id, "migrations": [evidence[vm] for vm in order],
                      "result": "passed"}), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--origin", required=True, help="HTTPS management origin")
    parser.add_argument("--ca-file", required=True, help="trusted management CA or self-signed certificate")
    parser.add_argument("--username", required=True, help="BBHyper admin username")
    parser.add_argument("--password-file", type=Path, help="read the login password from a private file")
    parser.add_argument("--timeout", type=int, default=600, help="maximum seconds for each BBHyper job")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--verify-source-restart", action="store_true",
                      help="restart the disposable source and verify ordinary Start VM before migration")
    mode.add_argument("--evacuate", action="store_true",
                      help="evacuate two writing guests one at a time through the management API")
    for role in ("source", "destination"):
        parser.add_argument(f"--{role}-host", required=True, type=uuid.UUID, help="management host ID")
        parser.add_argument(f"--{role}-ssh", required=True, help="root or passwordless sudo on the disposable host")
        parser.add_argument(f"--{role}-pool", required=True, help="dedicated OpenZFS pool GUID")
    parser.add_argument("--disposable-hosts", required=True, action="store_true",
                        help="confirm both hosts are dedicated to testing and keep the new VM and job as evidence")
    args = parser.parse_args()
    require(args.source_host != args.destination_host and args.source_pool != args.destination_pool and args.timeout >= 30,
            "Use distinct hosts and pool GUIDs with a timeout of at least 30 seconds")
    for guid in (args.source_pool, args.destination_pool):
        require(re.fullmatch(r"[1-9][0-9]{0,19}", guid) and int(guid) < 2**64, "Invalid OpenZFS pool GUID")
    boot_sector = build_boot_sector()
    password = args.password_file.read_text(encoding="utf-8").rstrip("\r\n") if args.password_file else getpass("BBHyper password: ")
    api = Management(args.origin, args.ca_file, args.username, password)
    del password
    operation = str(uuid.uuid4())
    guest_hosts = []
    for _ in range(2 if args.evacuate else 1):
        vm = str(uuid.uuid4())
        guest_hosts.append((Host(args.source_ssh, str(args.source_host), vm, args.source_pool),
                            Host(args.destination_ssh, str(args.destination_host), vm, args.destination_pool)))
        print(f"Test VM: {vm}", flush=True)
    if args.evacuate:
        print(f"Evacuation job: {operation}", flush=True)
        run_evacuation(args, api, guest_hosts, boot_sector, operation)
    else:
        print(f"Migration job: {operation}", flush=True)
        source, target = guest_hosts[0]
        run(args, api, source, target, secrets.token_hex(32), boot_sector, operation)


if __name__ == "__main__":
    try:
        main()
    except (RuntimeError, OSError, ValueError, KeyError) as error:
        sys.exit(f"Live migration acceptance failed: {error}")

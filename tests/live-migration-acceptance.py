"""Verify live migration, evacuation and rolling updates on disposable BBHyper hosts."""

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
ROLLING_GUEST = (ROOT / "tests/fixtures/rolling-update-guest.py").read_text(encoding="utf-8")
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
    def __init__(self, origin, ca_file, user, password, *, setup_installer_account=False):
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
        credentials = {"username": user, "password": password}
        if setup_installer_account:
            session, _ = self.request("/api/v1/session")
            require(session.get("setupRequired") is True and session.get("installerAccount") is True and session.get("user") is None,
                    "Expected a fresh appliance with credentials from its installer")
            self.request("/api/v1/setup", 204, credentials)
        else:
            self.request("/api/v1/login", 204, credentials)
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
            code = None
            if error.headers.get_content_type() == "application/json":
                with contextlib.suppress(ValueError):
                    details = json.loads(payload)
                    if isinstance(details, dict) and isinstance(details.get("code"), str):
                        code = details["code"]
            raise ManagementError(error.code, f"{request.get_method()} {path}: HTTP {error.code} ({code or error.reason})") from None
        with response:
            require(response.status == status, f"{request.get_method()} {path}: unexpected HTTP {response.status}")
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

    def await_job(self, location, timeout, observe=None, *, during_restart=False, expected="completed"):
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
            if state[0] == expected:
                return job
            if job["kind"] == "update.cluster" and state[0] in ("failed", "canceled", "recovery_required"):
                hosts = (job.get("result") or {}).get("hosts", [])
                summary = [{"hostId": host["id"], "phase": host["phase"],
                            "checks": [{"id": check["id"], "code": check.get("code"),
                                        "affected": check.get("affected", [])} for check in host.get("checks", [])],
                            **{key: host[key] for key in ("evacuationJobId", "scheduleJobId", "rebootJobId") if key in host}}
                           for host in hosts]
                print("BBHYPER_ROLLING_LAB_FAILURE", json.dumps({"jobId": job["id"], "code": state[2], "hosts": summary}), flush=True)
            require(state[0] in ("queued", "running", "retrying"), f"Job ended with {state}")
            time.sleep(0.5)
        raise TimeoutError(f"Job did not finish in time: {location}")


def ssh_python(target, timeout=8, config_file=None):
    require(re.fullmatch(r"(?:[a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9][a-zA-Z0-9_.:-]*", target),
            "Provide an SSH host, alias or user@host")
    config = ["-F", str(config_file)] if config_file is not None else []
    return ["ssh", *config, "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
            "-o", f"ConnectTimeout={timeout}", "-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=2", target]


def remote_python(ssh, program, *args):
    command = shlex.join(["python3", "-u", "-c", program, *args])
    return [*ssh, f'set -- {command}; if [ "$(id -u)" -eq 0 ]; then exec "$@"; else exec sudo -n "$@"; fi']


class Host:
    def __init__(self, target, host_id, vm, pool, config_file=None):
        self.ssh = ssh_python(target, config_file=config_file)
        self.id = host_id
        self.vm = vm
        self.pool = pool
        self.path = f"/api/v1/hosts/{host_id}/vms/{vm}"
        self.identity = None

    def invocation(self, action, **options):
        arguments = json.dumps({"action": action, "vm": self.vm, "pool": self.pool, **options})
        return remote_python(self.ssh, HOST_HELPER, arguments)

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


class GuestWitness:
    def __init__(self, ssh, vm, operation, max_gap, config_file=None):
        self.ssh = ssh_python(ssh, timeout=4, config_file=config_file)
        self.vm = vm
        self.operation = operation
        self.max_gap = max_gap
        self.boot = None
        self.sequence = 0
        self.last = None
        self.largest_gap = 0
        self.stop = threading.Event()
        self.error = None
        self.thread = threading.Thread(target=self.monitor, daemon=True)

    def __enter__(self):
        self.sample()
        self.thread.start()
        return self

    def __exit__(self, kind, value, trace):
        self.stop.set()
        self.thread.join(timeout=10)
        if kind is None:
            require(not self.thread.is_alive(), "The guest witness did not stop")
            self.watch()

    def monitor(self):
        try:
            while not self.stop.wait(0.35):
                self.sample()
        except (RuntimeError, ValueError, OSError, KeyError) as error:
            self.error = error

    def watch(self):
        if self.error is not None:
            raise RuntimeError(f"Guest witness failed: {self.error}") from None

    def wait_next(self):
        previous = self.sequence
        deadline = time.monotonic() + self.max_gap
        while self.sequence == previous:
            self.watch()
            require(time.monotonic() < deadline, "No guest write was confirmed after the cluster update")
            time.sleep(0.1)

    def sample(self):
        now = time.monotonic()
        if self.last is not None and now - self.last < 1:
            return
        number = self.sequence + 1
        try:
            output = subprocess.check_output(remote_python(self.ssh, ROLLING_GUEST, self.vm, self.operation, str(number)),
                                             stdin=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True, timeout=8)
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as error:
            if self.last is None or (isinstance(error, subprocess.CalledProcessError) and error.returncode != 255):
                raise RuntimeError(f"Guest probe failed: {error.stderr}") from None
            require(time.monotonic() - self.last <= self.max_gap, "The writing VM stopped responding during the cluster update")
            return
        proof = json.loads(output)
        boot = str(uuid.UUID(proof["bootId"]))
        require(proof["vmId"] == self.vm and proof["sequence"] == number and (self.boot is None or self.boot == boot),
                "The VM restarted, changed identity or lost its durable write sequence")
        observed = time.monotonic()
        if self.last is not None:
            self.largest_gap = max(self.largest_gap, observed - self.last)
            require(self.largest_gap <= self.max_gap, "Guest write acknowledgements exceeded the configured interval")
        self.boot, self.sequence, self.last = boot, number, observed


def job_time(value):
    observed = datetime.fromisoformat(value.replace("Z", "+00:00"))
    require(observed.tzinfo is not None, "A job timestamp lacks a timezone")
    return observed


def verify_rolling_boot(api, host, baseline, step, approved, operation, expect_health_error):
    require(approved["id"] == host.id and approved["nodeId"] == baseline["identity"]["nodeId"]
            and approved["version"] == baseline["version"], "The approved host differs from the original SSH observation")
    schedule_id, reboot_id = (str(uuid.UUID(step[key])) for key in ("scheduleJobId", "rebootJobId"))
    api.refresh(host)
    schedule, _ = api.request(f"/api/v1/jobs/{schedule_id}")
    reboot, _ = api.request(f"/api/v1/jobs/{reboot_id}")
    health, _ = api.request(f"/api/v1/updates/boot-jobs/{reboot_id}/health")
    expected_version = approved["targetVersion"]
    for action, job, job_id, receipt in (("schedule", schedule, schedule_id, "scheduled"), ("reboot", reboot, reboot_id, "installed")):
        require(job["id"] == job_id and job["kind"] == "update.boot" and job["hostId"] == host.id
                and job["status"] == "completed" and job["request"]["action"] == action
                and job["request"]["rollingUpdateId"] == operation and job["request"]["sourceJobId"] == approved["preparationId"]
                and job["result"]["operationId"] == job_id and job["result"]["planId"] == approved["planId"]
                and job["result"]["version"] == expected_version and job["result"]["scheduledBoot"] == baseline["identity"]["bootId"]
                and (job["result"]["state"] == receipt or (action == "reboot" and job["result"]["state"] == "rebooting")),
                f"The {action} receipt does not match the authorized package, host and original boot")
    require(job_time(schedule["finishedAt"]) <= job_time(reboot["createdAt"]), "The host was rebooted before the reservation was confirmed")
    boot = str(uuid.UUID(health["bootId"]))
    require(health["operationId"] == reboot_id and health["hostId"] == host.id and health["version"] == expected_version
            and boot != baseline["identity"]["bootId"] and health["previousKernel"] == baseline["kernel"],
            "The after-check is not bound to a new boot of the approved host")
    observed = host.call("boot", expected_identity={"nodeId": baseline["identity"]["nodeId"], "bootId": boot})
    require(observed["version"] == expected_version and observed["kernel"] == health["kernel"]
            and observed["poolName"] == baseline["poolName"], "SSH did not confirm the reported post-update host")
    checks = {row["id"]: row.get("code") for row in health["checks"]}
    required = {"reboot", "kernel", "services", "network", "storage", "quorum"}
    require(required <= checks.keys() and checks["reboot"] is None, "The after-check lacks required host evidence")
    if expect_health_error:
        require(health["state"] == "needs_attention" and expect_health_error in checks.values(),
                f"The after-check did not report the expected lab failure: {checks}")
    else:
        require(health["state"] == "ready" and all(code is None for code in checks.values()), f"Host health checks failed: {checks}")
        require(any(check["id"] == "inventory" and not check.get("code") for check in step["checks"]),
                "Placement resumed without confirming the new boot in management inventory")
    return {"hostId": host.id, "rebootId": reboot_id, "bootId": boot, "version": expected_version, "kernel": health["kernel"],
            "checks": checks}, schedule, reboot


def rolling_inventory(api, hosts, guest, active_owner):
    for host in hosts:
        api.refresh(host)
    inventory, _ = api.request("/api/v1/inventory")
    connections = {entry["id"]: entry for entry in inventory["hosts"]}
    host_ids = {host.id for host in hosts}
    for host in hosts:
        entry = connections[host.id]
        nodes = [resource for resource in inventory["resources"] if resource["kind"] == "host"
                 and resource["hostId"] == host.id and not resource.get("stale")]
        require(entry["status"] == "reachable" and len(nodes) == 1 and nodes[0]["externalId"] == host.identity["nodeId"],
                f"SSH node does not match the current enrollment for {host.id}")
    workloads = [resource for resource in inventory["resources"] if resource["hostId"] in host_ids
                 and resource["kind"] in ("vm", "container") and resource["status"] != "stopped"]
    require(len(workloads) == 1 and workloads[0]["kind"] == "vm" and workloads[0]["hostId"] == active_owner
            and workloads[0]["externalId"] == guest and workloads[0]["status"] == "running"
            and not workloads[0].get("stale") and not workloads[0].get("paused"),
            "The specified Linux test VM must be the only running workload on these hosts")


def run_rolling(args, api, source, target, operation):
    ordered = [target, source]
    vm = source.vm
    before = {}
    for host in ordered:
        baseline = host.call("boot")
        host.identity = baseline["identity"]
        before[host.id] = baseline
    require(all(source.identity[key] != target.identity[key] for key in ("nodeId", "bootId")), "Hosts are not separate running systems")
    rolling_inventory(api, ordered, vm, source.id)
    with GuestWitness(args.guest_ssh, vm, operation, args.guest_max_gap, args.ssh_config) as witness:
        evidence = rolling_evidence(args, api, source, target, before, operation, witness)
    print(json.dumps({**evidence, "result": "passed", "rollingUpdateId": operation, "manifestId": args.manifest,
                      "vmId": vm, "guestBootId": witness.boot, "guestWriteAcknowledgements": witness.sequence,
                      "maxGuestWriteGapMs": round(witness.largest_gap * 1000)}), flush=True)


def report_rolling_destination_failure(api, job, source, target):
    hosts = (job.get("result") or {}).get("hosts", [])
    if not any(host["id"] == source.id and any(check.get("code") == "evacuation_guest_blocked"
               for check in host.get("checks", [])) for host in hosts):
        return

    path = source.path + "/live-migration-destinations"
    report = {"jobId": job["id"], "sourceId": source.id, "targetId": target.id, "observations": []}
    for phase in ("after-failure", "after-refresh"):
        observation = {"phase": phase}
        try:
            if phase == "after-refresh":
                api.refresh(target)
                api.refresh(source)
            view, _ = api.request(path)
            observation["sourceIssue"] = view.get("sourceIssue")
            observation["candidate"] = next((entry["status"] for entry in view["destinations"]
                                             if entry["id"] == target.id), None)
            checked, _ = api.request(path + "/" + target.id)
            observation["inspection"] = checked["status"]
            placement, _ = api.request(f"/api/v1/hosts/{target.id}/placement")
            observation["placementPaused"] = placement["paused"]
        except (RuntimeError, ValueError, KeyError, OSError) as error:
            observation["error"] = type(error).__name__
            if isinstance(error, ManagementError):
                observation["httpStatus"] = error.status
        report["observations"].append(observation)
    print("BBHYPER_ROLLING_LAB_DESTINATION_FAILURE", json.dumps(report), flush=True)


def report_rolling_evacuations(api, job, hosts):
    def job_state(entry):
        return {key: entry.get(key) for key in ("id", "kind", "status", "phase", "errorCode")} | {
            "events": [{key: event.get(key) for key in ("status", "detail")}
                       for event in entry.get("events", [])[-12:]],
        }

    for step in (job.get("result") or {}).get("hosts", []):
        operation = step.get("evacuationJobId")
        if not operation:
            continue
        report = {"hostId": step["id"], "evacuationId": operation, "migrations": []}
        try:
            evacuation, _ = api.request(f"/api/v1/jobs/{uuid.UUID(operation)}")
            report["evacuation"] = job_state(evacuation)
            for move in (evacuation.get("result") or {}).get("moves", []):
                migration_id = uuid.UUID(move["jobId"])
                migration, _ = api.request(f"/api/v1/jobs/{migration_id}")
                detail = job_state(migration) | {
                    "destinationHostId": move.get("destinationHostId"),
                    "vmId": move.get("vmId"),
                    "state": move.get("state"),
                }
                host = hosts.get(move.get("destinationHostId"))
                if host and host.vm == move.get("vmId") and migration["status"] != "completed":
                    try:
                        output = subprocess.check_output(
                            host.invocation("rolling-activation-health", operation=str(migration_id)),
                            stdin=subprocess.DEVNULL, text=True, timeout=16,
                        )
                        detail["activation"] = json.loads(output)
                    except (subprocess.CalledProcessError, subprocess.TimeoutExpired, ValueError, OSError) as error:
                        detail["activationError"] = type(error).__name__
                report["migrations"].append(detail)
        except (RuntimeError, ValueError, KeyError, OSError) as error:
            report["observationError"] = type(error).__name__
        print("BBHYPER_ROLLING_LAB_EVACUATION_FAILURE", json.dumps(report), flush=True)


def report_rolling_storage_failure(api, job, hosts):
    for step in (job.get("result") or {}).get("hosts", []):
        if not any(check["id"] == "storage" and check.get("code") for check in step.get("checks", [])):
            continue
        host = hosts[step["id"]]
        diagnostic = {"hostId": host.id, "expectedPool": host.pool}
        try:
            output = subprocess.check_output(
                host.invocation("rolling-storage-health"), stdin=subprocess.DEVNULL, text=True, timeout=30,
            )
            diagnostic["host"] = json.loads(output)
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired, ValueError, OSError) as error:
            diagnostic["hostError"] = type(error).__name__
        try:
            health, _ = api.request(f"/api/v1/updates/boot-jobs/{step['rebootJobId']}/health")
            diagnostic["healthRecheck"] = {key: health.get(key) for key in ("state", "bootId", "checks")}
            api.refresh(host)
            inventory, _ = api.request("/api/v1/inventory")
            entry = next(item for item in inventory["hosts"] if item["id"] == host.id)
            zfs = entry["capabilities"].get("zfs") or {}
            diagnostic["inventory"] = {
                "state": zfs.get("state"),
                "pool": next((pool for pool in zfs.get("pools", []) if pool["guid"] == host.pool), None),
            }
        except (StopIteration, RuntimeError, ValueError, KeyError, OSError) as error:
            diagnostic["managementError"] = type(error).__name__
        print("BBHYPER_ROLLING_LAB_STORAGE_FAILURE", json.dumps(diagnostic), flush=True)


def rolling_evidence(args, api, source, target, before, operation, witness):
    ordered = [target, source]
    vm = source.vm
    candidate, _ = api.request(source.path + "/live-migration-destinations/" + target.id)
    require(candidate["status"] == "migration_checks_confirmed" and candidate["diskPool"] == before[target.id]["poolName"],
            f"The destination cannot receive the test VM on the requested pool: {candidate}")
    query = urllib.parse.urlencode({"clusterId": args.cluster, "channel": args.channel, "manifestId": args.manifest})
    preflight, _ = api.request("/api/v1/updates/rolling-preflight?" + query)
    allowed = {host.id for host in ordered}
    require(preflight["clusterId"] == str(args.cluster) and preflight["manifestId"] == args.manifest and preflight["channel"] == args.channel
            and {entry["id"] for entry in preflight["hosts"]} == allowed, "The rollout must contain only the two disposable hosts")
    require(preflight["ready"] and re.fullmatch(r"[a-f0-9]{64}", preflight.get("revision", ""))
            and preflight["order"] == [host.id for host in ordered],
            f"Expected an eligible rollout with the empty destination first: {preflight['order']} {preflight['hosts']}")
    approval = {"id": operation, "clusterId": str(args.cluster), "channel": args.channel, "manifestId": args.manifest,
                "revision": preflight["revision"], "approveReboots": True}
    location = api.queue("/api/v1/updates/rolling-jobs", approval, "update.cluster", "")
    expect_fault = args.expect_health_error
    try:
        parent = api.await_job(location, args.timeout, witness.watch, during_restart=True,
                               expected="failed" if expect_fault else "completed")
    except (RuntimeError, TimeoutError):
        with contextlib.suppress(RuntimeError, ValueError, KeyError, OSError):
            failed, _ = api.request(location)
            report_rolling_evacuations(api, failed, {host.id: host for host in ordered})
            report_rolling_destination_failure(api, failed, source, target)
            report_rolling_storage_failure(api, failed, {host.id: host for host in ordered})
        raise
    if expect_fault:
        report_rolling_destination_failure(api, parent, source, target)
    request = parent["request"]
    plan = request["plan"]
    require(request["approval"] == approval and plan["clusterId"] == approval["clusterId"]
            and plan["manifestId"] == approval["manifestId"] and plan["channel"] == approval["channel"]
            and [entry["id"] for entry in plan["hosts"]] == [host.id for host in ordered],
            "The persistent request changed the approved cluster, package or order")
    approved_hosts = {entry["id"]: entry for entry in plan["hosts"]}
    steps = parent["result"]["hosts"]
    require([entry["id"] for entry in steps] == ([target.id] if expect_fault else [host.id for host in ordered]),
            "An unexpected host started, or a required host did not finish")
    first = steps[0]
    require(not first.get("evacuationJobId"), "The empty first host unexpectedly needed evacuation")
    evidence, _, _ = verify_rolling_boot(api, target, before[target.id], first, approved_hosts[target.id], operation, expect_fault)
    results = [evidence]
    migration_id = None
    if expect_fault:
        require(parent["errorCode"] == "rolling_update_health_failed" and first["phase"] == "health"
                and any(check.get("code") == expect_fault for check in first["checks"]), "The parent did not stop at the expected failed after-check")
        placement, _ = api.request(f"/api/v1/hosts/{target.id}/placement")
        require(placement == {"paused": True, "revision": first["pauseId"]}, "Placement was resumed on the unhealthy host")
        saved = source.call("boot")
        require(saved == before[source.id], "The second host rebooted despite the failure")
        rolling_inventory(api, ordered, vm, source.id)
    else:
        require(all(entry["phase"] == "completed" for entry in steps), "A host was skipped")
        second = steps[1]
        evacuation_id = str(uuid.UUID(second["evacuationJobId"]))
        evacuation, _ = api.request(f"/api/v1/jobs/{evacuation_id}")
        require(evacuation["request"]["rollingUpdateId"] == operation and evacuation["status"] == "completed",
                "The second host's evacuation does not belong to this rollout")
        migration = evacuation_children(api, evacuation, evacuation_id, [vm], source.id, target.id)[vm]
        migration_id = migration["id"]
        owner = migration["result"]["ownership"]["owner"]
        require(owner == {"nodeId": target.identity["nodeId"], "bootId": evidence["bootId"]},
                "The guest did not migrate to the updated destination boot")
        evidence, schedule, reboot = verify_rolling_boot(api, source, before[source.id], second, approved_hosts[source.id], operation, None)
        results.append(evidence)
        finished = [job_time(event["at"]) for event in parent["events"]
                    if event["status"] == "running" and event.get("detail") == "completed"]
        require(len(finished) == 2 and finished[0] <= job_time(evacuation["createdAt"])
                <= job_time(evacuation["finishedAt"]) <= job_time(schedule["createdAt"])
                <= job_time(reboot["createdAt"]) <= finished[1],
                "The second host was processed before the first recovered, or reboot was queued before guest evacuation")
        for host, step in zip(ordered, steps):
            placement, _ = api.request(f"/api/v1/hosts/{host.id}/placement")
            require(placement == {"paused": False, "revision": step["resumeId"]}, "The recovered host did not resume placement")
        rolling_inventory(api, ordered, vm, target.id)
    witness.wait_next()
    require(witness.sequence >= 3, "Too few guest writes were seen during the cluster update")
    return {"hosts": results, "migrationId": migration_id, "expectedHealthFailure": expect_fault}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--origin", required=True, help="HTTPS management origin")
    parser.add_argument("--ca-file", required=True, help="trusted management CA or self-signed certificate")
    parser.add_argument("--username", required=True, help="BBHyper admin username")
    parser.add_argument("--password-file", type=Path, help="read the login password from a private file")
    parser.add_argument("--ssh-config", type=Path, help="OpenSSH configuration for the three test connections")
    parser.add_argument("--timeout", type=int, default=600, help="maximum seconds for each BBHyper job")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--verify-source-restart", action="store_true",
                      help="restart the disposable source and verify ordinary Start VM before migration")
    mode.add_argument("--evacuate", action="store_true",
                      help="evacuate two writing guests one at a time through the management API")
    mode.add_argument("--rolling-update", action="store_true",
                      help="update an empty destination, then evacuate and update the second host")
    parser.add_argument("--cluster", type=uuid.UUID, help="management cluster ID for the rolling update")
    parser.add_argument("--manifest", help="verified update manifest SHA-256 prepared on both hosts")
    parser.add_argument("--channel", choices=("development", "beta", "stable"), default="development")
    parser.add_argument("--guest-id", type=uuid.UUID, help="running Linux test VM with a tested backup on the source")
    parser.add_argument("--guest-ssh", help="root or passwordless sudo on the test VM")
    parser.add_argument("--guest-max-gap", type=int, default=30, help="maximum seconds between acknowledged guest writes")
    parser.add_argument("--expect-health-error", choices=("update_health_services_unready", "update_health_pools_unready",
                                                          "update_health_quorum_unconfirmed"),
                        help="first host must report this independently arranged post-boot lab fault")
    for role in ("source", "destination"):
        parser.add_argument(f"--{role}-host", required=True, type=uuid.UUID, help="management host ID")
        parser.add_argument(f"--{role}-ssh", required=True, help="root or passwordless sudo on the disposable host")
        parser.add_argument(f"--{role}-pool", required=True, help="dedicated OpenZFS pool GUID")
    parser.add_argument("--disposable-hosts", required=True, action="store_true",
                        help="confirm both hosts are dedicated to testing and keep the new VM and job as evidence")
    args = parser.parse_args()
    require(args.ssh_config is None or args.ssh_config.is_file(), "The SSH configuration must be a readable file")
    require(args.source_host != args.destination_host and args.source_pool != args.destination_pool and args.timeout >= 30,
            "Use distinct hosts and pool GUIDs with a timeout of at least 30 seconds")
    for guid in (args.source_pool, args.destination_pool):
        require(re.fullmatch(r"[1-9][0-9]{0,19}", guid) and int(guid) < 2**64, "Invalid OpenZFS pool GUID")
    if args.rolling_update:
        require(args.cluster and re.fullmatch(r"[a-f0-9]{64}", args.manifest or "") and args.guest_id and args.guest_ssh
                and args.guest_max_gap >= 5, "Rolling mode requires a cluster, signed manifest, guest id, SSH and at least five seconds per probe")
        boot_sector = None
    else:
        require(not (args.cluster or args.manifest or args.guest_id or args.guest_ssh or args.expect_health_error),
                "The cluster, manifest, guest and health fault options require --rolling-update")
        boot_sector = build_boot_sector()
    password = args.password_file.read_text(encoding="utf-8").rstrip("\r\n") if args.password_file else getpass("BBHyper password: ")
    api = Management(args.origin, args.ca_file, args.username, password)
    del password
    operation = str(uuid.uuid4())
    if args.rolling_update:
        vm = str(args.guest_id)
        source = Host(args.source_ssh, str(args.source_host), vm, args.source_pool, args.ssh_config)
        target = Host(args.destination_ssh, str(args.destination_host), vm, args.destination_pool, args.ssh_config)
        print(f"Rolling update job: {operation}, test VM: {vm}", flush=True)
        run_rolling(args, api, source, target, operation)
        return
    guest_hosts = []
    for _ in range(2 if args.evacuate else 1):
        vm = str(uuid.uuid4())
        guest_hosts.append((Host(args.source_ssh, str(args.source_host), vm, args.source_pool, args.ssh_config),
                            Host(args.destination_ssh, str(args.destination_host), vm, args.destination_pool, args.ssh_config)))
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

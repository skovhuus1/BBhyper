"""Verify first-run and session handling through a running HTTPS deployment."""

import argparse
import http.cookiejar
import json
import os
import re
import secrets
import ssl
import subprocess
import time
import urllib.error
import urllib.request
import uuid
from pathlib import Path


arguments = argparse.ArgumentParser(description=__doc__)
arguments.add_argument("--expect-initialized", action="store_true", help="check the persisted setup state after restart")
arguments.add_argument("--expect-local-node", action="store_true", help="check atomic local agent enrollment")
arguments.add_argument("--expect-local-node-unavailable", action="store_true", help="verify rollback without the local agent")
arguments.add_argument("--expect-vm-unsupported", action="store_true", help="exercise the job queue with a node lacking QEMU")
arguments.add_argument("--expect-iso-queue", action="store_true", help="exercise the real batch queue and verify the node's public-source boundary")
arguments.add_argument("--expect-notifications", action="store_true", help="interrupt the disposable Compose test node and check alerts")
arguments.add_argument("--monitoring-token-file", type=Path, help="create a private temporary token for the monitoring integration test")
args = arguments.parse_args()
state = Path(".bbhyper")
with (state / "compose.env").open(encoding="utf-8") as settings:
    origin = next(line.strip().partition("=")[2] for line in settings if line.startswith("BBHYPER_PUBLIC_ORIGIN="))

cookies = http.cookiejar.CookieJar()
client = urllib.request.build_opener(
    urllib.request.ProxyHandler({}),
    urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=str(state / "tls.crt"))),
    urllib.request.HTTPCookieProcessor(cookies),
)


def request(path, status, *, body=None, csrf=None, origin_header=None, extra_headers=None, opener=client):
    headers = {"Accept": "application/json"}
    headers.update(extra_headers or {})
    if body is not None or csrf is not None:
        headers["Origin"] = origin if origin_header is None else origin_header
    elif origin_header is not None:
        headers["Origin"] = origin_header
    if csrf is not None:
        headers["X-CSRF-Token"] = csrf
    if body is not None:
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(
        origin + path,
        data=json.dumps(body).encode() if body is not None else None,
        headers=headers,
        method="POST" if body is not None or csrf is not None or origin_header is not None else "GET",
    )
    try:
        response = opener.open(req, timeout=15)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        allowed = status if isinstance(status, tuple) else (status,)
        assert response.status in allowed, f"{req.method} {path}: expected HTTP {status}, got {response.status}"
        payload = response.read()
        if response.headers.get_content_type() == "application/json":
            payload = json.loads(payload)
        return payload, response.headers


for attempt in range(25):
    try:
        ready, _ = request("/health/ready", 200)
        break
    except urllib.error.URLError as error:
        if isinstance(error.reason, ssl.SSLCertVerificationError) or attempt == 24:
            raise
        time.sleep(1)
assert ready["status"] == "ready"
if args.expect_initialized:
    session, _ = request("/api/v1/session", 200)
    assert not session["setupRequired"] and session["user"] is None
    request("/api/v1/inventory", 401)
    print("Administratoropsætning og adgangskontrol er bevaret efter genstart.")
    raise SystemExit(0)
html, page_headers = request("/", 200)
assert b"<title>BBhyper</title>" in html
assert "frame-ancestors 'none'" in page_headers["Content-Security-Policy"]
script = re.search(rb'<script[^>]+src="(/assets/[^"]+\.js)"', html)
assert script is not None, "Built frontend asset was missing from the index"
request(script[1].decode("ascii"), 200)
request("/api/v1/inventory", 401)
request("/api/v1/media/catalog", 401)
request("/api/v1/alerts", 401)
request("/metrics", 401)
session, _ = request("/api/v1/session", 200)
assert session["setupRequired"] and session["user"] is None

account = {"email": "smoke@example.test", "password": secrets.token_urlsafe(27)}
setup = account
if args.expect_local_node_unavailable:
    rejection, _ = request("/api/v1/setup", 503, body={**setup, "email": "smoke-failure@example.test"})
    assert rejection["code"] == "local_agent_unavailable"
    session, _ = request("/api/v1/session", 200)
    assert session["setupRequired"] and session["user"] is None
    print("Adminopsætningen kan gentages efter en utilgængelig værtsagent.")
    raise SystemExit(0)
request("/api/v1/setup", 403, body=setup, origin_header="https://invalid.example.test")
request("/api/v1/setup", 401, body={**setup, "bootstrapToken": secrets.token_urlsafe(34)})
_, headers = request("/api/v1/setup", 204, body=setup)
cookie = headers.get("Set-Cookie", "")
assert cookie.startswith("__Host-bbhyper-session=") and all(
    flag in cookie.split("; ") for flag in ("Secure", "HttpOnly", "SameSite=Strict", "Path=/")
)

session, _ = request("/api/v1/session", 200)
assert not session["setupRequired"] and session["user"]["email"] == account["email"]
inventory, _ = request("/api/v1/inventory", 200)
if args.expect_local_node:
    assert len(inventory["hosts"]) == 1
    node, = inventory["hosts"]
    assert node["endpoint"] == "https://127.0.0.1:9450" and node["status"] == "reachable"
    host, = [entry for entry in inventory["resources"] if entry["kind"] == "host"]
    assert host["node"] == node["hostname"] and host["hostId"] == node["id"] and not host["stale"]
    refresh_path = "/api/v1/hosts/" + node["id"] + "/refresh"
    request(refresh_path, 403, origin_header=origin)
    request(refresh_path, 204, csrf=session["csrfToken"])
    os_catalog, _ = request("/api/v1/media/catalog", 200)
    configured_sources = {source["id"]: source for source in
                          json.loads(Path("backend/catalog/sources.json").read_text(encoding="utf-8"))}
    assert sorted(source["id"] for source in os_catalog["sources"]) == sorted(configured_sources)
    assert {offer["product"] for offer in os_catalog["windows"]} == {
        "Windows 10", "Windows 11", "Windows Server 2022", "Windows Server 2025"
    }
    for offer in os_catalog["windows"]:
        assert offer["downloadPage"].startswith("https://www.microsoft.com/")
        if offer["id"]:
            assert re.fullmatch(r"[a-f0-9]{64}", offer["id"]) and offer["languages"]
            if not offer.get("evaluation"):
                assert all(re.fullmatch(r"[a-f0-9]{64}", language["sha256"]) for language in offer["languages"])
    for image in os_catalog["images"]:
        assert image["architecture"] == "amd64" and re.fullmatch(r"[a-f0-9]{64}", image["sha256"])
        configured = configured_sources[image["sourceId"]]
        assert image["family"] == configured["family"]
        if image["family"] == "centos":
            assert image["signer"] == "" and image["url"].startswith(configured["base"])
        else:
            assert re.fullmatch(r"[A-F0-9]{40}", image["signer"])
        if image["family"] == "opensuse" and not image.get("rolling"):
            assert re.fullmatch(r"[a-f0-9]{128}", image["sha512"])
        if image["family"] in {"alpine", "archlinux"}:
            assert image["signatureOnHost"] and image["signer"] == configured["fingerprint"]
            assert "publisherSignature" not in image
    unknown, _ = request("/api/v1/hosts/" + node["id"] + "/isos/catalog", 404, csrf=session["csrfToken"],
                         body={"items": [{"id": str(uuid.uuid4()), "imageId": "0"*64}]})
    assert unknown["code"] == "catalog_image_missing"
    bad_reference = {"id": str(uuid.uuid4()), "name": "Untrusted reference", "vcpus": 1, "memoryMiB": 128, "diskGiB": 1,
                     "iso": "file.iso", "isoSha256": "0"*64, "isoTemporary": True}
    rejected, _ = request("/api/v1/hosts/" + node["id"] + "/vms", 400, csrf=session["csrfToken"], body=bad_reference)
    assert rejected["code"] == "invalid_vm"
    if args.expect_vm_unsupported:
        vm = {"id": str(uuid.uuid4()), "name": "CI guest", "vcpus": 1, "memoryMiB": 128, "diskGiB": 1, "start": False}
        path = "/api/v1/hosts/" + node["id"] + "/vms"
        request(path, 403, body=vm)
        csrf = session["csrfToken"]
        missing_network, _ = request(path, 409, csrf=csrf, body={**vm, "networkVlan": 1})
        assert missing_network["code"] == "vm_network_unavailable", missing_network
        queued, headers = request(path, 202, csrf=csrf, body=vm)
        location = "/api/v1/jobs/" + vm["id"]
        assert queued["id"] == vm["id"] and headers["Location"] == location
        replay, _ = request(path, 202, csrf=csrf, body=vm)
        assert replay["id"] == queued["id"]
        conflict, _ = request(path, 409, csrf=csrf, body={**vm, "name": "Different definition"})
        assert conflict["code"] == "vm_job_conflict"
        for attempt in range(25):
            job, _ = request(location, 200)
            if job["status"] in ("failed", "completed", "recovery_required"):
                break
            time.sleep(1)
        assert job["status"] == "failed" and job["errorCode"] == "compute_unavailable", job
        assert [event["status"] for event in job["events"]] == ["queued", "running", "failed"]
        jobs, _ = request("/api/v1/jobs", 200)
        assert [item["id"] for item in jobs] == [vm["id"]]
        print("VM-job er køsat én gang, afvist af en vært uden QEMU og gemt med fuld statushistorik.")
    if args.expect_notifications:
        assert args.expect_vm_unsupported, "notification test requires the failed fixture job"
        alerts, _ = request("/api/v1/alerts", 200)
        failed, = [item for item in alerts["alerts"] if item["subjectId"] == vm["id"]]
        assert failed["kind"] == "job.failed" and failed["severity"] == "warning"
        ack = f'/api/v1/alerts/{failed["id"]}/ack'
        request(ack, 403, origin_header=origin)
        request(ack, 204, csrf=session["csrfToken"])
        window_path = "/api/v1/alerts/maintenance"
        request(window_path, 204, csrf=session["csrfToken"], body={"hostId": node["id"], "reason": "CI", "minutes": 5})
        windows, _ = request(window_path, 200)
        window, = windows["windows"]
        compose = ["docker", "compose", "--env-file", ".bbhyper/compose.env", "-f", "compose.yaml",
                   "-f", "tests/compose.local-node.yaml"]
        subprocess.run([*compose, "stop", "local-node"], check=True, timeout=30)
        try:
            request(refresh_path, 502, csrf=session["csrfToken"])
            request(refresh_path, 502, csrf=session["csrfToken"])
            alerts, _ = request("/api/v1/alerts", 200)
            offline, = [item for item in alerts["alerts"] if item["kind"] == "host.unreachable"]
            assert offline["subjectId"] == node["id"] and offline["suppressed"] and offline["observations"] >= 2
        finally:
            subprocess.run([*compose, "up", "-d", "--wait", "--wait-timeout", "45", "local-node"], check=True, timeout=60)
        for attempt in range(10):
            payload, _ = request(refresh_path, (204, 502), csrf=session["csrfToken"])
            if payload == b"":
                break
            time.sleep(1)
        else:
            raise AssertionError("The restarted test agent did not become reachable")
        history, _ = request("/api/v1/alerts?view=history", 200)
        archived, = [item for item in history["alerts"] if item["id"] == offline["id"]]
        assert archived["resolvedAt"] is not None
        request(f'{window_path}/{window["id"]}/cancel', 204, csrf=session["csrfToken"])
        print("BBHYPER_DEPLOYED_ALERTS_OK")
    if args.expect_iso_queue:
        assert node["capabilities"]["isoImport"]
        private_query_fixture = "synthetic-query-for-redaction-test"
        items = [{"id": str(uuid.uuid4()), "url": f"https://localhost/{name}.iso?value={private_query_fixture}"}
                 for name in ("first", "second")]
        path = "/api/v1/hosts/" + node["id"] + "/isos"
        request(path, 403, body={"items": items})
        csrf = session["csrfToken"]
        queued, _ = request(path, 202, csrf=csrf, body={"items": items})
        repeated, _ = request(path, 202, csrf=csrf, body={"items": items})
        assert {job["id"] for job in queued} == {item["id"] for item in items}
        assert [job["id"] for job in queued] == [job["id"] for job in repeated]
        assert private_query_fixture not in json.dumps(queued)
        changed = [dict(items[0], url=items[0]["url"] + "&change=1"), items[1]]
        conflict, _ = request(path, 409, csrf=csrf, body={"items": changed})
        assert conflict["code"] == "iso_conflict"
        for item in items:
            for attempt in range(25):
                job, _ = request("/api/v1/jobs/" + item["id"], 200)
                if job["status"] in ("failed", "completed", "recovery_required"):
                    break
                time.sleep(1)
            assert job["kind"] == "iso.download" and job["status"] == "failed" and job["errorCode"] == "iso_source_blocked", job
            assert private_query_fixture not in json.dumps(job)
            assert [event["status"] for event in job["events"]] == ["queued", "running", "failed"]
        print("ISO-batch er gemt én gang, kildeparametre er skjult, og værtsagenten afviste den interne adresse.")
else:
    assert not inventory["hosts"] and not inventory["resources"]
catalog, _ = request("/api/v1/features", 200)
assert [item["id"] for item in catalog["features"]] == [f"{i:03d}" for i in range(1, 101)]
if args.monitoring_token_file is not None:
    isolated = urllib.request.build_opener(
        urllib.request.ProxyHandler({}),
        urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=str(state / "tls.crt"))),
    )
    tokens_path = "/api/v1/tokens"
    token_input = {"name": "CI inventory", "scope": "inventory.read", "days": 1}
    request(tokens_path, 403, body=token_input)
    request(tokens_path, 403, body={**token_input, "scope": "vms.power"}, csrf=session["csrfToken"])
    request(tokens_path, 400, body={**token_input, "days": 366}, csrf=session["csrfToken"])
    issued, headers = request(tokens_path, 201, body=token_input, csrf=session["csrfToken"])
    assert headers["Cache-Control"] == "no-store"
    assert re.fullmatch(r"bbhat_[A-Za-z0-9_-]{43}", issued["secret"])
    auth_header = {"Authorization": "Bearer " + issued["secret"]}
    directory, _ = request(tokens_path, 200)
    assert issued["token"] in directory["tokens"] and issued["secret"] not in json.dumps(directory)
    assert set(directory["scopes"]) == {"features.read", "inventory.read", "tasks.read", "metrics.read", "audit.read"}
    request("/api/v1/inventory", 401, extra_headers=auth_header)
    request("/api/v1/inventory", 200, extra_headers=auth_header, opener=isolated)
    request("/api/v1/jobs", 403, extra_headers=auth_header, opener=isolated)
    request(tokens_path, 403, body=token_input, extra_headers=auth_header, opener=isolated)
    request("/metrics", 401, extra_headers=auth_header, opener=isolated)
    revoke_path = tokens_path + "/" + issued["token"]["id"] + "/revoke"
    for _ in range(2):
        request(revoke_path, 204, csrf=session["csrfToken"])
    request("/api/v1/inventory", 401, extra_headers=auth_header, opener=isolated)
    current, _ = request("/api/v1/session", 200)
    assert current["user"]["id"] == session["user"]["id"]
    print("API-token med afgrænset læseadgang, tilbagekaldelse og uændret brugersession verificeret.")
    request("/metrics", 401)
    request("/api/v1/metrics/tokens", 403, body={"name": "No CSRF", "days": 1})
    created, headers = request(
        "/api/v1/metrics/tokens", 201, body={"name": "CI token lifecycle", "days": 1}, csrf=session["csrfToken"]
    )
    assert headers["Cache-Control"] == "no-store"
    secret = created["secret"]
    assert re.fullmatch(r"bbhmt_[A-Za-z0-9_-]{43}", secret)
    bearer = {"Authorization": "Bearer " + secret}
    listed, _ = request("/api/v1/metrics/tokens", 200)
    assert listed["tokens"] == [created["token"]] and secret not in json.dumps(listed)
    plain, headers = request("/metrics", 200, extra_headers={**bearer, "Accept": "text/plain;version=0.0.4"})
    assert headers.get_content_type() == "text/plain" and headers.get_param("version") == "0.0.4"
    assert b"bbhyper_resource_metrics_available{" in plain and b'name=' not in plain and b'endpoint=' not in plain
    extended, headers = request(
        "/metrics", 200, extra_headers={**bearer, "Accept": "application/openmetrics-text;version=1.0.0"}
    )
    assert headers.get_content_type() == "application/openmetrics-text" and headers.get_param("version") == "1.0.0"
    assert extended.endswith(b"# EOF\n") and secret.encode() not in extended
    revoke = f'/api/v1/metrics/tokens/{created["token"]["id"]}/revoke'
    request(revoke, 204, csrf=session["csrfToken"])
    request(revoke, 204, csrf=session["csrfToken"])
    request("/metrics", 401, extra_headers=bearer)

    scrape, _ = request(
        "/api/v1/metrics/tokens", 201, body={"name": "CI Prometheus", "days": 1}, csrf=session["csrfToken"]
    )
    with os.fdopen(os.open(args.monitoring_token_file, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), "w") as credential_file:
        credential_file.write(scrape["secret"] + "\n")
    print("Målingseksportens adgang, formater, labels og tilbagekaldelse er verificeret.")

request("/api/v1/setup", 409, body=setup)
request("/api/v1/logout", 403, origin_header=origin)
request("/api/v1/logout", 204, csrf=session["csrfToken"])
request("/api/v1/inventory", 401)
request("/api/v1/login", 204, body=account)
session, _ = request("/api/v1/session", 200)
assert session["user"]["email"] == account["email"]

print("HTTPS, statiske filer, førstegangsopsætning, sessions, CSRF, inventar og kravregister er verificeret.")

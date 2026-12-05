#!/usr/bin/env python3
"""Boot the signed media through a firmware guest controlled by a TLS BMC fixture."""

import base64
import http.server
import json
from pathlib import Path
import secrets
import shutil
import socket
import ssl
import subprocess
import sys
import tempfile
import threading
import time

from PIL import Image, ImageOps


SYSTEM = "/redfish/v1/Systems/Node"
UUID = "14e04c41-4d18-438e-a80a-86aba9c4a975"
MEDIA = SYSTEM + "/VirtualMedia"
SLOT = MEDIA + "/CD"
INSERT = SLOT + "/Actions/VirtualMedia.InsertMedia"
RESET = SYSTEM + "/Actions/ComputerSystem.Reset"
ISO_PATH = "/BBHyper-amd64.iso"


class Fixture:
    def __init__(self, work, image, mode):
        self.work, self.image, self.mode = work, image, mode
        self.password = secrets.token_urlsafe(24)
        self.authorization = "Basic " + base64.b64encode(f"operator:{self.password}".encode()).decode()
        self.lock = threading.Lock()
        self.mounted = False
        self.optical_once = False
        self.power_calls = 0
        self.process = None
        self.record = work / "start.json"
        self.qmp_socket = work / "qmp"

    def power_state(self):
        if self.process is None or self.process.poll() is not None:
            return "Off"
        return "On" if self.qmp_socket.exists() else "PoweringOn"

    def start(self):
        assert self.mounted and self.optical_once and self.power_calls == 0
        record = json.loads(self.record.read_text())
        assert record["uuid"] == UUID and record["system"] == SYSTEM and record["slot"] == SLOT
        args = [
            "qemu-system-x86_64", "-machine", "q35", "-accel", "kvm", "-m", "2048",
            "-smp", "2", "-display", "none", "-monitor", "none", "-nic", "none",
            "-boot", "once=d,strict=on", "-cdrom", str(self.image),
            "-qmp", f"unix:{self.qmp_socket},server=on,wait=off",
        ]
        if self.mode == "uefi":
            variables = self.work / "ovmf-vars.fd"
            shutil.copyfile("/usr/share/OVMF/OVMF_VARS_4M.fd", variables)
            args += [
                "-drive", "if=pflash,format=raw,readonly=on,file=/usr/share/OVMF/OVMF_CODE_4M.fd",
                "-drive", f"if=pflash,format=raw,file={variables}",
            ]
        self.process = subprocess.Popen(args)
        self.optical_once = False
        self.power_calls += 1

    def stop(self):
        if self.process is not None and self.process.poll() is None:
            self.process.terminate()
            try:
                self.process.wait(timeout=10)
            except subprocess.TimeoutExpired:
                self.process.kill()
                self.process.wait(timeout=10)

    def qmp(self, command, **arguments):
        with socket.socket(socket.AF_UNIX) as monitor:
            monitor.settimeout(4)
            monitor.connect(str(self.qmp_socket))
            with monitor.makefile("rwb") as stream:
                assert "QMP" in json.loads(stream.readline())
                for action in ({"execute": "qmp_capabilities", "id": "enable"},
                               {"execute": command, "arguments": arguments, "id": "action"}):
                    stream.write(json.dumps(action).encode() + b"\n")
                    stream.flush()
                    for line in stream:
                        reply = json.loads(line)
                        if reply.get("id") == action["id"]:
                            if "error" in reply:
                                raise AssertionError(reply)
                            break
                    else:
                        raise OSError("QMP closed its response")
                return reply["return"]

    def wait_for_welcome(self):
        screen = self.work / "screen.ppm"
        input_file = self.work / "ocr.png"
        last_text = ""
        ocr_timeouts = 0
        deadline = time.monotonic() + 150
        while time.monotonic() < deadline:
            if self.process is None or self.process.poll() is not None:
                raise AssertionError("QEMU exited before the guided installer opened")
            try:
                self.qmp("screendump", filename=str(screen))
            except OSError:
                time.sleep(2)
                continue
            with Image.open(screen) as capture:
                gray = ImageOps.autocontrast(capture.convert("L"))
                gray.resize((gray.width * 2, gray.height * 2)).save(input_file)
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                break
            try:
                last_text = subprocess.check_output(
                    ["tesseract", str(input_file), "stdout", "--psm", "11"],
                    text=True, stderr=subprocess.DEVNULL, timeout=min(10, remaining),
                )
            except subprocess.TimeoutExpired:
                ocr_timeouts += 1
            else:
                text = "".join(filter(str.isalnum, last_text.lower()))
                if "welcometobbhyper" in text or "velkommentilbbhyper" in text:
                    return
            time.sleep(2)
        raise AssertionError(f"BBHyper's installer welcome screen did not appear. OCR timeouts: {ocr_timeouts}. Last screen:\n{last_text}")


class Server(http.server.ThreadingHTTPServer):
    def __init__(self, fixture, certificate, key):
        super().__init__(("127.0.0.1", 0), Handler)
        self.fixture = fixture
        self.origin = f"https://127.0.0.1:{self.server_port}"
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls.load_cert_chain(certificate, key)
        self.socket = tls.wrap_socket(self.socket, server_side=True)


class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, _message, *_args):
        pass

    def reply(self, body=None, status=200, etag=None):
        self.send_response(status)
        if etag:
            self.send_header("ETag", etag)
        if body is not None:
            self.send_header("Content-Type", "application/json")
        self.end_headers()
        if body is not None:
            self.wfile.write(json.dumps(body).encode())

    def do_GET(self):
        fixture = self.server.fixture
        if self.path == ISO_PATH:
            assert self.headers.get("Authorization") is None
            self.send_response(200)
            self.send_header("Content-Length", str(fixture.image.stat().st_size))
            self.end_headers()
            with fixture.image.open("rb") as source:
                shutil.copyfileobj(source, self.wfile, length=1 << 20)
            return
        self.redfish("GET")

    def do_PATCH(self):
        self.redfish("PATCH")

    def do_POST(self):
        self.redfish("POST")

    def redfish(self, method):
        fixture = self.server.fixture
        if self.headers.get("Authorization") != fixture.authorization:
            self.reply(status=401)
            return
        image = self.server.origin + ISO_PATH
        with fixture.lock:
            if method == "GET" and self.path == SYSTEM:
                self.reply({
                    "@odata.id": SYSTEM, "UUID": UUID, "SystemType": "Physical",
                    "PowerState": fixture.power_state(), "VirtualMedia": {"@odata.id": MEDIA},
                    "Boot": {"BootSourceOverrideEnabled": "Once" if fixture.optical_once else "Disabled",
                             "BootSourceOverrideTarget": "Cd", "BootSourceOverrideTarget@Redfish.AllowableValues": ["Cd"]},
                    "Actions": {"#ComputerSystem.Reset": {"target": RESET, "ResetType@Redfish.AllowableValues": ["On"]}},
                }, etag='"fixture"')
            elif method == "GET" and self.path == MEDIA:
                self.reply({"@odata.id": MEDIA, "Members": [{"@odata.id": SLOT}]})
            elif method == "GET" and self.path == SLOT:
                self.reply({"@odata.id": SLOT, "MediaTypes": ["DVD"], "Image": image if fixture.mounted else "",
                            "Inserted": fixture.mounted, "WriteProtected": True,
                            "Actions": {"#VirtualMedia.InsertMedia": {"target": INSERT}}})
            elif method == "POST" and self.path == INSERT:
                assert not fixture.mounted and self.body() == {"Image": image, "Inserted": True, "WriteProtected": True}
                fixture.mounted = True
                self.reply(status=204)
            elif method == "PATCH" and self.path == SYSTEM:
                assert fixture.mounted and self.headers.get("If-Match") == '"fixture"'
                assert self.body() == {"Boot": {"BootSourceOverrideEnabled": "Once", "BootSourceOverrideTarget": "Cd"}}
                fixture.optical_once = True
                self.reply(status=204)
            elif method == "POST" and self.path == RESET:
                assert self.body() == {"ResetType": "On"}
                fixture.start()
                self.reply(status=202)
            else:
                self.reply(status=404)

    def body(self):
        return json.loads(self.rfile.read(int(self.headers["Content-Length"])))


def main():
    tool, image, manifest, signature, public_key = (Path(arg).resolve(strict=True) for arg in sys.argv[1:6])
    mode = sys.argv[6]
    assert mode in ("bios", "uefi")
    with tempfile.TemporaryDirectory(prefix="bbhr-") as directory:
        work = Path(directory)
        fixture = Fixture(work, image, mode)
        certificate, key = work / "tls.pem", work / "tls-key.pem"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                        "-subj", "/CN=127.0.0.1", "-addext", "subjectAltName=IP:127.0.0.1",
                        "-keyout", str(key), "-out", str(certificate)],
                       check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        password = work / "password"
        password.write_text(fixture.password, encoding="utf-8")
        password.chmod(0o600)
        with Server(fixture, certificate, key) as server:
            worker = threading.Thread(target=server.serve_forever)
            worker.start()
            try:
                command = [str(tool), "stage-bmc-media", "--origin", server.origin, "--system", SYSTEM,
                           "--uuid", UUID, "--bmc-ca", str(certificate), "--username", "operator",
                           "--password-file", str(password), "--slot", SLOT, "--iso-url", server.origin + ISO_PATH,
                           "--media-ca", str(certificate), "--manifest", str(manifest), "--signature", str(signature),
                           "--public-key", str(public_key), "--boot-once", "--power-on", "--start-record", str(fixture.record)]
                result = json.loads(subprocess.check_output(command, timeout=180))
                assert result["powerState"] == "On" and not result["reusedRecord"] and fixture.power_calls == 1
                assert fixture.qmp("query-status")["running"]
                fixture.wait_for_welcome()
                fixture.stop()
                fixture.mounted = False
                result = json.loads(subprocess.check_output(command, timeout=20))
                assert result["powerState"] == "Off" and result["reusedRecord"] and fixture.power_calls == 1
                print(f"BBHYPER_REDFISH_GUIDED_INSTALLER_WELCOME {mode}")
            finally:
                fixture.stop()
                server.shutdown()
                worker.join(timeout=10)


if __name__ == "__main__":
    main()

"""One disposable management endpoint in the compute guest's private TAP network."""
import hmac
import http.server
import json
from pathlib import Path
import ssl
import sys
import time
import urllib.request
import uuid

root = Path(sys.argv[1])
settings = json.loads((root / "bbhyper-management-join.json").read_bytes())
assert settings["origin"] == "https://192.0.2.46"
assert settings["nodeAddress"] == "192.0.2.45"
host_id = str(uuid.uuid4())


def inventory(claim):
    context = ssl.create_default_context(cadata=claim["agentCertificate"])
    context.load_cert_chain(root / "controller.pem", root / "controller.key")
    client = urllib.request.build_opener(urllib.request.ProxyHandler({}), urllib.request.HTTPSHandler(context=context))
    request = urllib.request.Request("https://192.0.2.45:9450/v1/inventory",
                                     headers={"Authorization": "Bearer " + claim["agentToken"]})
    for _ in range(14):
        try:
            with client.open(request, timeout=2) as response:
                info = json.load(response)
            assert info["agentId"] == claim["agentId"]
            assert info["systemUuid"] == settings["systemUuid"]
            assert info["version"] == settings["version"]
            assert info["capabilities"]["installationRole"] == "compute"
            return
        except OSError:
            time.sleep(0.5)
    raise RuntimeError("no managed mTLS inventory")


class Controller(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        if (self.client_address[0] != settings["nodeAddress"] or
                self.path != "/api/v1/node-joins/" + settings["launchId"] + "/claim" or
                self.headers.get("Origin") != settings["origin"] or
                not hmac.compare_digest(self.headers.get("Authorization", ""), "Bearer " + settings["secret"])):
            self.send_error(403)
            return
        length = int(self.headers["Content-Length"])
        assert 0 < length < 32768
        claim = json.loads(self.rfile.read(length))
        inventory(claim)
        self.send_response(200)
        self.end_headers()
        self.wfile.write(json.dumps({"hostId": host_id}).encode())
        self.wfile.flush()
        self.server.enrolled = True


with http.server.HTTPServer(("192.0.2.46", 443), Controller) as server:
    tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    tls.load_cert_chain(root / "controller.pem", root / "controller.key")
    server.socket = tls.wrap_socket(server.socket, server_side=True)
    server.enrolled = False
    server.timeout = 5
    deadline = time.monotonic() + 980
    while not server.enrolled and time.monotonic() < deadline:
        server.handle_request()
    assert server.enrolled
    (root / "confirmed").touch()

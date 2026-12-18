"""Authorize during signing, then upload after publication without any credentials."""
import argparse
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import shutil
import struct
import subprocess
import tempfile

HOST = "update.boltbytes.com"


def authorize(channel, digest, key):
    notes = os.environ["PUBLIC_NOTES"] + "\n\n" + os.environ["PUBLIC_LIMITATIONS"]
    if re.search(r"github\.com|githubusercontent\.com|skovhuus1(/|%2f)bbhyper", notes, re.I):
        raise ValueError("Remove private repository links from release notes.")
    content = notes.encode()
    if len(content) > 65472:
        raise ValueError("Release notes too long.")
    with tempfile.TemporaryDirectory() as work:
        source = Path(work) / "announcement"
        source.write_bytes(f"BBHyper distribution v1\n{channel}\n{digest}\n".encode() + content)
        sig = subprocess.check_output(["openssl", "pkeyutl", "-sign", "-rawin", "-inkey", str(key), "-in", str(source)])
    if len(sig) != 64:
        raise ValueError("Expected an Ed25519 signature.")
    return sig + content


def deliver(directory, header, channel, digest, manifest):
    signature = (directory / "release-manifest.sig").read_bytes()
    package = directory / "bbhyper-update-amd64.tar.zst"
    asset = next(a for a in json.loads(manifest)["artifacts"] if a["name"] == package.name)
    with package.open("rb") as source:
        if asset["size"] != package.stat().st_size or hashlib.file_digest(source, "sha256").hexdigest() != asset["sha256"]:
            raise ValueError("Local package has changed.")
    prefix = struct.pack(">I", len(header)) + header + struct.pack(">IH", len(manifest), len(signature)) + manifest + signature
    path = f"/api/v1/distribution/{channel}"
    connection = http.client.HTTPSConnection(HOST, timeout=300)
    try:
        connection.request("GET", path + "/latest")
        response = connection.getresponse()
        data = response.read(2 << 20)
        if response.status not in (200, 204):
            raise ValueError(f"Distribution feed unavailable ({response.status})")
        import base64
        if response.status == 200 and base64.b64decode(json.loads(data)["manifest"]) == manifest:
            print("Already published", digest)
            return
        with tempfile.TemporaryFile() as body, package.open("rb") as source:
            body.write(prefix)
            shutil.copyfileobj(source, body, 1 << 20)
            size = body.tell()
            body.seek(0)
            connection.request("PUT", path + "/packages/" + digest, body=body, headers={
                "Content-Type": "application/vnd.bbhyper.update", "Content-Length": str(size)})
            response = connection.getresponse()
            response.read(4096)
            if response.status not in (200, 201):
                raise ValueError(f"Distribution rejected package ({response.status})")
        connection.request("GET", path + "/latest")
        response = connection.getresponse()
        if response.status != 200 or base64.b64decode(json.loads(response.read(2 << 20))["manifest"]) != manifest:
            raise ValueError("Published manifest not confirmed.")
        print("Published", digest)
    finally:
        connection.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("header", type=Path)
    parser.add_argument("--authorize", type=Path)
    args = parser.parse_args()
    payload = (args.directory / "release-manifest.json").read_bytes()
    channel = json.loads(payload)["channel"]
    if channel not in {"stable", "development", "beta"}:
        raise ValueError("Invalid channel.")
    digest = hashlib.sha256(payload).hexdigest()
    if args.authorize:
        args.header.write_bytes(authorize(channel, digest, args.authorize))
    else:
        deliver(args.directory, args.header.read_bytes(), channel, digest, payload)

#!/bin/bash
set -euo pipefail
umask 077

directory=$1
version=$2
hardware=$3
mkdir -- "$directory"
openssl req -x509 -newkey ed25519 -nodes -days 1 -subj '/CN=BBHyper isolated profile fixture' \
    -addext subjectAltName=IP:192.0.2.46 -addext basicConstraints=critical,CA:FALSE -addext extendedKeyUsage=clientAuth,serverAuth \
    -keyout "$directory/controller.key" -out "$directory/controller.pem" 2>/dev/null
python3 - "$directory" "$version" "$hardware" <<'PY'
from datetime import datetime, timedelta, timezone
import json
from pathlib import Path
import secrets
import struct
import sys
import uuid

root = Path(sys.argv[1])
controller = (root / "controller.pem").read_text()
profile = {
    "schema": 1, "launchId": str(uuid.uuid4()), "systemUuid": sys.argv[3], "version": sys.argv[2],
    "nodeAddress": "192.0.2.45", "origin": "https://192.0.2.46",
    "webTrust": controller, "controllerCertificate": controller, "secret": secrets.token_urlsafe(32),
    "expiresAt": (datetime.now(timezone.utc) + timedelta(hours=4)).isoformat(),
}
(root / "bbhyper-management-join.json").write_text(json.dumps(profile))
# The fixture uses an MBR disk signature and one FAT partition at sector 2048.
with (root / "profile.raw").open("wb") as disk:
    record = bytearray(512)
    record[440:444] = struct.pack("<I", 0xC61DD02F)
    record[450] = 0x0E
    record[454:462] = struct.pack("<II", 2048, 32768)
    record[510:] = b"\x55\xaa"
    disk.write(record)
    disk.truncate((2048 + 32768) * 512)
PY
truncate -s 16M "$directory/profile.fat"
mkfs.vfat "$directory/profile.fat" >/dev/null
mcopy -i "$directory/profile.fat" "$directory/bbhyper-management-join.json" ::bbhyper-management-join.json
dd if="$directory/profile.fat" of="$directory/profile.raw" bs=512 seek=2048 conv=notrunc status=none

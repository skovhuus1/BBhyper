"""Verify durable writes and identity inside a disposable Linux guest."""

import errno
import json
import os
from pathlib import Path
import stat
import sys
import uuid


def main(vm_id, operation_id, sequence):
    vm_id, operation_id = str(uuid.UUID(vm_id)), str(uuid.UUID(operation_id))
    sequence = int(sequence)
    if not 0 < sequence < 10**12:
        raise ValueError("Invalid probe sequence")
    dmi = Path("/sys/class/dmi/id/product_uuid").read_text().strip().lower()
    if dmi != vm_id:
        raise RuntimeError("The SSH guest does not match the test VM")
    boot = str(uuid.UUID(Path("/proc/sys/kernel/random/boot_id").read_text().strip()))
    path = "/var/tmp/bbh-update-" + operation_id
    flags = os.O_RDWR | os.O_NOFOLLOW
    if sequence == 1:
        try:
            fd = os.open(path, flags | os.O_CREAT | os.O_EXCL, 0o600)
        except OSError as error:
            if error.errno != errno.EEXIST:
                raise
            fd = os.open(path, flags)
    else:
        fd = os.open(path, flags)
    with os.fdopen(fd, "r+b", buffering=0) as witness:
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode) or info.st_uid != os.geteuid() or stat.S_IMODE(info.st_mode) != 0o600:
            raise RuntimeError("Unexpected probe file")
        previous = witness.read(64)
        desired = f"{sequence:012d}\n".encode()
        expected = f"{sequence - 1:012d}\n".encode() if sequence > 1 else b""
        # A dropped SSH reply may follow a committed write of this sequence.
        if previous not in (expected, desired):
            raise RuntimeError("The previous acknowledged guest write was lost")
        witness.seek(0)
        if witness.write(desired) != len(desired):
            raise RuntimeError("Incomplete guest write")
        os.fsync(fd)
        witness.seek(0)
        if witness.read(64) != desired:
            raise RuntimeError("Could not reread the durable guest write")
    print(json.dumps({"vmId": vm_id, "bootId": boot, "sequence": sequence}))


if __name__ == "__main__":
    main(*sys.argv[1:])

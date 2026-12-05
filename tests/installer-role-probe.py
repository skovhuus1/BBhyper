#!/usr/bin/env python3
"""Drive the packaged installation guide and finish hooks on disposable QEMU guests."""

import codecs
import gzip
import os
from pathlib import Path
import pty
import select
import shutil
import subprocess
import sys
import tempfile
import time


class Console:
    def __init__(self, fd):
        self.fd = fd
        self.decoder = codecs.getincrementaldecoder("utf-8")(errors="replace")
        self.output = ""
        self.offset = 0

    def send(self, expected, answer=""):
        deadline = time.monotonic() + 40
        while time.monotonic() < deadline:
            position = self.output.find(expected, self.offset)
            if position >= 0:
                self.offset = position + len(expected)
                os.write(self.fd, answer.encode() + b"\n")
                return
            if select.select([self.fd], [], [], 0.5)[0]:
                self.output += self.decoder.decode(os.read(self.fd, 16384))
        raise AssertionError(f"Installer prompt missing: {expected!r}")


def guided(console, language, role):
    da = language == "da"
    console.send("Welcome to BBHyper")
    console.send("Installation language", "2" if da else "1")
    console.send("Tastaturlayout" if da else "Keyboard layout", "1")
    console.send("Serverens tidszone" if da else "Server time zone", "1")
    console.send("BBHyper-servernavn" if da else "BBHyper server name", "fixture-node")
    console.send("Managementnetværk" if da else "Management network", "3")
    if role == "quorum":
        console.send("Quorumvært" if da else "Quorum host", "4")
    elif role == "backup":
        console.send("Backupvært" if da else "Backup host", "3")
    else:
        console.send("Virtualiseringsvært" if da else "Virtualization host", "2" if role == "compute" else "1")
    console.send("Brugernavn til lokal administrator" if da else "Local administrator username", "fixtureadmin")
    console.send("Adgangskode til lokal administrator" if da else "Local administrator password", "testgain-492")
    console.send("Gentag administratorens adgangskode" if da else "Repeat the administrator password", "testgain-492")
    if role != "all-in-one":
        console.send("BBHyper-registreringskode" if da else "BBHyper host registration code")


def boot(directory, name, args, expected, language=None):
    control = directory / (name + ".log")
    master, slave = pty.openpty()
    console = Console(master)
    command = [
        "qemu-system-x86_64", "-machine", "q35", "-accel", "kvm", "-m", "1024", "-smp", "2",
        "-display", "none", "-monitor", "none", "-nic", "none", "-serial", "stdio",
        "-serial", f"file:{control}", "-kernel", str(directory / "vmlinuz"),
        "-initrd", str(directory / "initrd.gz"), "-no-reboot", "-append",
        f"console=ttyS0,115200 TERM=vt102 DEBIAN_FRONTEND=text priority=high quiet {args}",
    ]
    try:
        process = subprocess.Popen(command, stdin=slave, stdout=slave, stderr=slave)
        try:
            if language:
                guided(console, language, expected)
            assert process.wait(timeout=45) == 0
            assert f"BBHYPER_GUIDED_ROLE_OK {expected}" in control.read_text(encoding="utf-8").splitlines()
            print(f"BBHYPER_INSTALLER_ROLE_PROBE_OK {name}", flush=True)
        except Exception:
            print(console.output[-7000:], file=sys.stderr)
            if control.exists():
                print(control.read_text(encoding="utf-8", errors="replace"), file=sys.stderr)
            raise
        finally:
            if process.poll() is None:
                process.kill()
                process.wait(timeout=5)
    finally:
        os.close(slave)
        os.close(master)


def main(image):
    hook = Path(__file__).with_name("installer-role-check.sh")
    with tempfile.TemporaryDirectory(prefix="bbh-role-") as work:
        directory = Path(work)
        subprocess.run(["xorriso", "-osirrox", "on", "-indev", f"stdio:{image}",
                        "-extract", "/install/vmlinuz", str(directory / "vmlinuz"),
                        "-extract", "/install/initrd.gz", str(directory / "initrd.gz")],
                       check=True, stdout=subprocess.DEVNULL)
        overlay = directory / "overlay"
        launch = Path("usr/lib/debian-installer.d/S67bbh-role-check")
        (overlay / launch).parent.mkdir(parents=True)
        shutil.copyfile(hook, overlay / launch)
        payload = subprocess.check_output(["cpio", "--quiet", "-o", "-H", "newc"],
                                          input=f"{launch}\n".encode(), cwd=overlay)
        with (directory / "initrd.gz").open("ab") as initrd:
            initrd.write(gzip.compress(payload, mtime=0))
        boot(directory, "compute-da", "bbhyper.guided=1", "compute", "da")
        boot(directory, "compute-en", "bbhyper.guided=1", "compute", "en")
        boot(directory, "backup-da", "bbhyper.guided=1", "backup", "da")
        boot(directory, "backup-en", "bbhyper.guided=1", "backup", "en")
        boot(directory, "quorum-da", "bbhyper.guided=1", "quorum", "da")
        boot(directory, "quorum-en", "bbhyper.guided=1", "quorum", "en")
        boot(directory, "all-in-one-en", "bbhyper.guided=1", "all-in-one", "en")
        boot(directory, "unattended-default", "", "all-in-one")
        boot(directory, "unattended-compute", "bbhyper.role=compute", "compute")
        boot(directory, "unattended-backup", "bbhyper.role=backup", "backup")
        boot(directory, "unattended-quorum", "bbhyper.role=quorum", "quorum")
        boot(directory, "invalid", "bbh.test-invalid-role=1 bbhyper.role=unknown", "invalid")
        boot(directory, "duplicate", "bbh.test-invalid-role=1 bbhyper.role=all-in-one bbhyper.role=compute", "invalid")


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve(strict=True))

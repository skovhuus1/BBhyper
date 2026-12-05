import re
import socket
import sys
import time
from pathlib import Path


work = Path(sys.argv[1])
serial_log = work / "installer.log"
escape = re.compile(rb"\x1b(?:\[[0-?]*[ -/]*[@-~]|[()][A-Za-z0-9]|[A-Za-z])")
cursor = 0


def expect(prompt: bytes, timeout: int = 100, installing: bool = False) -> None:
    global cursor
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        screen = escape.sub(b"", serial_log.read_bytes()) if serial_log.exists() else b""
        index = screen.lower().find(prompt.lower(), cursor)
        if index != -1:
            cursor = index + len(prompt)
            print(prompt.decode(), flush=True)
            time.sleep(0.55)
            return
        if installing:
            visible = screen[cursor:]
            if b"Debian installer main menu" in visible:
                raise SystemExit("The installer returned to its main menu before partitioning completed.")
            if b"Write the changes to the storage devices and configure RAID?" in visible:
                raise SystemExit("The installer asked for another RAID confirmation after both disks were confirmed.")
        time.sleep(0.25)
    raise SystemExit(f"Installer did not show {prompt!r}")


def send(*keys: bytes) -> None:
    with socket.socket(socket.AF_UNIX) as terminal:
        terminal.connect(str(work / "console.sock"))
        for key in keys:
            terminal.sendall(key)
            time.sleep(0.25)


enter = b"\r"
down = b"\x1b[B"
disposable_password = b"bbhyper-guided-raid-test-guest"
for prompt in (
    b"Welcome to BBHyper",
    b"Installation language",
    b"Keyboard layout",
    b"Server time zone",
    b"BBHyper server name",
):
    expect(prompt)
    send(enter)
expect(b"Management network")
send(down, down, enter)
expect(b"What will this server do?")
send(enter)
expect(b"Local administrator username")
send(enter)
expect(b"Local administrator password")
send(disposable_password, enter)
expect(b"Repeat the administrator password")
send(disposable_password, enter)


def pick_mirror() -> None:
    expect(b"Choose the BBHyper system disk", timeout=420)
    send(down, enter)
    expect(b"Choose the system disk layout")
    send(down, enter)
    expect(b"Choose the second system disk")
    send(enter)
    expect(b"Choose the BBHyper system filesystem")
    send(down, enter)
    expect(b"confirm the RAID 1 installation")


pick_mirror()
send(b"/dev/vda /dev/vdc", enter)
expect(b"The confirmation must match the displayed disk paths exactly")
send(enter)
pick_mirror()
send(b"/dev/vda /dev/vdb", enter)
expect(b"BBHYPER_RAID_INSTALL_OK", timeout=960, installing=True)

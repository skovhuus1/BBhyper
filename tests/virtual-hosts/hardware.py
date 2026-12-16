import concurrent.futures
import json
import pathlib
import subprocess
import sys

lab = pathlib.Path(sys.argv[1])


def boot(host):
    args = ["sudo", "qemu-system-x86_64", "-machine", "pc,accel=kvm", "-m", "768",
            "-nodefaults", "-no-reboot", "-display", "none", "-serial", "stdio",
            "-smbios", "type=1,serial=" + host, "-kernel", str(lab / "kernel"),
            "-initrd", str(lab / "initrd"), "-append", "console=ttyS0 quiet panic=1"]
    for i in range(2):
        image = lab / f"{host}-{i}.raw"
        with image.open("xb") as f:
            f.truncate(128 << 20)
        args.extend(["-drive", f"file={image},format=raw,if=none,id=d{i}",
                     "-device", f"nvme,drive=d{i},serial={host}-{i},addr={5+i}"])
    run = subprocess.run(args, timeout=100, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    log = run.stdout.decode(errors="replace")
    print(host, log[-5000:], flush=True)
    run.check_returncode()
    assert "BBH_HARDWARE_DONE" in log and "PASS: TestVirtualHostHardware" in log
    for line in log.splitlines():
        if line.startswith("BBH_READING "):
            _, phase, data = line.split(" ", 2)
            assert phase in ("before", "after", "recovered", "baseline", "loaded")
            (lab / f"{host}-{phase}.json").write_text(json.dumps(json.loads(data)))


with concurrent.futures.ThreadPoolExecutor(2) as pool:
    list(pool.map(boot, ["BBHLAB-A", "BBHLAB-B"]))

"""Only packaged in the ephemeral IOMMU guest."""
import json
import os
from pathlib import Path
import subprocess
import resource
import uuid
import pci

assert os.getppid() == 1 and Path("/child.cpio.gz").is_file()
pci.BASE.mkdir(parents=True)
pf = Path("/sys/class/net/eth0/device").resolve(strict=True)
subprocess.run(["ip", "link", "set", "eth0", "up"], check=True)
display = next(p for p in pci.PCI.iterdir() if pci.read(p/"class").startswith("0x03"))
(display/"driver_override").write_text("vfio-pci")
(pci.PCI.parent/"drivers_probe").write_text(display.name)


def denies(group, uid):
    pid = os.fork()
    if pid == 0:
        os.setgroups([])
        os.setgid(uid)
        os.setuid(uid)
        try:
            fd = os.open(group, os.O_RDWR)
        except PermissionError:
            os._exit(0)
        except OSError:
            os._exit(2)
        os.close(fd)
        os._exit(1)
    assert os.waitpid(pid, 0)[1] == 0, "VFIO group readable by a different or expired guest"


def guest(record, mode, owner):
    vm = str(uuid.uuid4())
    runtime = pci.RUNTIME/("bbhyper-guest-"+vm)
    runtime.mkdir(mode=0o700)
    os.chown(runtime, owner, owner)
    pci.exclusive(vm, record)
    pci.save(pci.BASE/(vm+".json"), json.dumps(record))
    pci.grant(vm, record)
    node = pci.DEV/"bbhyper-vfio"/vm
    assert node.stat().st_uid == owner
    try:
        pci.exclusive(str(uuid.uuid4()), record)
    except ValueError:
        pass
    else:
        raise AssertionError("duplicate VFIO allocation")
    args = ["qemu-system-x86_64", "-machine", "q35,accel=tcg", "-cpu", "max",
            "-nodefaults", "-display", "none", "-serial", "stdio", "-no-reboot",
            "-m", "512", "-kernel", "/kernel", "-initrd", "/child.cpio.gz",
            "-append", "console=ttyS0 quiet panic=1 net.ifnames=0 "+mode,
            "-device", "vfio-pci,host="+record["device"]]
    if record["kind"]=="vgpu":
        args[-1]="vfio-pci,sysfsdev="+str(pci.MDEV/record["device"])
    # Match the per-service BindPaths device and LimitMEMLOCK settings.
    # No systemd is running inside this disposable initramfs.
    group = pci.DEV/"vfio"/str(record["group"])
    subprocess.run(["mount", "-o", "bind", node, group], check=True)
    denies(group, 60002 if owner == 60003 else 60003)
    resource.setrlimit(resource.RLIMIT_MEMLOCK, (resource.RLIM_INFINITY, resource.RLIM_INFINITY))
    return subprocess.Popen(args, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                            user=owner, group=owner, extra_groups=[]), vm


def finish(work, marker):
    proc, vm = work
    log = proc.communicate(timeout=140)[0].decode(errors="replace")
    print(log[-2200:])
    assert proc.returncode == 0 and marker in log
    os.environ["RUNTIME_DIRECTORY"] = str(pci.RUNTIME/("bbhyper-guest-"+vm))
    from types import SimpleNamespace
    record = json.loads((pci.BASE/(vm+".json")).read_text())
    group = pci.DEV/"vfio"/str(record["group"])
    owner = group.stat().st_uid
    assert owner != 0
    subprocess.run(["umount", group], check=True)
    pci.handle(SimpleNamespace(action="release", vm=vm))
    denies(group, owner)
    print("BBH_VFIO_UNPRIVILEGED_RELEASE_OK", record["kind"])
    assert not (pci.DEV/"bbhyper-vfio"/vm).exists()


if Path("/mdpy.ko").exists():
    print("Testing Linux mediated display",list(Path("/sys/class/mdev_bus").glob("*")))
    profile=next(Path("/sys/class/mdev_bus/mdpy/mdev_supported_types").iterdir())
    identifier=str(uuid.uuid4())
    record=pci.create_vgpu("mdpy",profile.name,identifier)
    work=guest(record,"display",60004)
    finish(work,"BBH_DISPLAY_OK")
    (pci.BASE/(work[1]+".json")).unlink()
    pci.remove_vgpu(identifier)
    assert not (pci.MDEV/identifier).exists()
    print("BBH_MDEV_OK")
    raise SystemExit(0)

print("Testing emulated display through VFIO", display.name)
finish(guest(pci.identify("gpu", display.name), "display", 60001), "BBH_DISPLAY_OK")
print("Testing emulated SR-IOV", pf.name)
vfs = pci.create_vfs(pf.name, 2)
assert len({r["group"] for r in vfs}) == 2
for i in range(2):
    subprocess.run(["ip", "link", "set", "eth0", "vf", str(i),
                    "mac", "02:00:00:00:00:"+str(11+i)], check=True)
guests = [guest(record, "net", 60002+i) for i, record in enumerate(vfs)]
for i, work in enumerate(guests):
    finish(work, "BBH_VF_OK_"+str(11+i))

assert pci.create_vfs(pf.name, 2) == vfs
try:
    pci.remove_vfs(pf.name)
except ValueError:
    pass
else:
    raise AssertionError("reserved VF removed")
for _, vm in guests:
    (pci.BASE/(vm+".json")).unlink()
pci.remove_vfs(pf.name)
assert pci.read(pf/"sriov_numvfs") == "0"

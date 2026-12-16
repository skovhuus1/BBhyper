"""One exclusive IOMMU group per VM. No automatic rebinding of host devices."""
import argparse, fcntl, json, os, re, stat, subprocess, tempfile, uuid
from pathlib import Path

PCI=Path("/sys/bus/pci/devices")
MDEV=Path("/sys/bus/mdev/devices")
GROUPS=Path("/sys/kernel/iommu_groups")
UNITS=Path("/etc/systemd/system")
DEV=Path("/dev")
BASE=Path("/etc/bbhyper/pci")
VMS=Path("/etc/bbhyper/vms")
RUNTIME=Path("/run")
BDF=r"[0-9a-f]{4}:[0-9a-f]{2}:[01][0-9a-f]\.[0-7]"

def require(ok, message):
    if not ok:
        raise ValueError(message)

def valid_uuid(s):
    return str(uuid.UUID(s))==s

def read(p):
    return p.read_text().strip()

def display_identity(parent):
    # The Linux mdpy reference driver has a virtual parent and no PCI ids.
    if parent.name=="mdpy" and parent.is_relative_to(Path("/sys/devices/virtual")):
        require(parent==(Path("/sys/class/mdev_bus/mdpy")).resolve(strict=True),"unrecognised virtual display")
        return dict(parent="mdpy",vendor="linux",model="mdpy")
    require(re.fullmatch(BDF,parent.name) and read(parent/"class").startswith("0x03"),"not a display controller")
    return dict(parent=parent.name,vendor=read(parent/"vendor"),model=read(parent/"device"))

def identify(kind,device):
    if kind=="vgpu":
        require(valid_uuid(device),"invalid mediated device")
        path=MDEV/device
        parent=path.resolve(strict=True).parent
        identity=display_identity(parent)
        subtype=(path/"mdev_type").resolve(strict=True).name
        require(read(path/"mdev_type/device_api")=="vfio-pci","unsupported mediated driver")
    else:
        require(kind in ("gpu","vf") and re.fullmatch(BDF,device),"invalid PCI function")
        path=PCI/device
        require((path/"driver").resolve(strict=True).name=="vfio-pci","bind the dedicated device to vfio-pci first")
        if kind=="vf":
            parent=(path/"physfn").resolve(strict=True)
            require(read(path/"class").startswith("0x02"),"not a network VF")
            matches=[p.name for p in parent.glob("virtfn*") if p.resolve()==path.resolve()]
            require(len(matches)==1,"unknown VF index")
            subtype=matches[0]
        else:
            require(read(path/"class").startswith("0x03"),"not a display controller")
            require(not (path/"boot_vga").exists() or read(path/"boot_vga")=="0","host boot GPU")
            parent=path.resolve(strict=True)
            subtype="physical"
    group=(path/"iommu_group").resolve(strict=True)
    require(group.parent==GROUPS and group.name.isdecimal(),"missing IOMMU group")
    members=list((group/"devices").iterdir())
    require(len(members)==1 and members[0].resolve()==path.resolve(),"shared or changed IOMMU group")
    if kind=="vgpu":
        return dict(kind=kind,device=device,group=int(group.name),subtype=subtype,**identity)
    require(re.fullmatch(BDF,parent.name),"invalid parent")
    return dict(kind=kind,device=device,group=int(group.name),parent=parent.name,subtype=subtype,
                vendor=read(parent/"vendor"),model=read(parent/"device"))

def save(path,text,mode=0o600):
    path.parent.mkdir(mode=0o755,exist_ok=True,parents=True)
    with tempfile.NamedTemporaryFile(mode="w",dir=path.parent,delete=False) as f:
        f.write(text)
        f.flush()
        os.fchmod(f.fileno(),mode)
        os.fsync(f.fileno())
    os.replace(f.name,path)
    d=os.open(path.parent,os.O_DIRECTORY)
    try: os.fsync(d)
    finally: os.close(d)

def guard_display(vm,record,claim=False):
    if record["kind"]!="gpu":
        return
    address=record["device"]
    lease=BASE/"gpu-owners"/address
    if lease.exists():
        require(read(lease)==vm,"non-resettable display dedicated to another VM")
        return
    if claim and not (PCI/address/"reset").exists():
        save(lease,vm)

def exclusive(vm,record):
    guard_display(vm,record)
    for p in BASE.glob("*.json"):
        if p.stem==vm: continue
        other=json.loads(p.read_text())
        require(other["device"]!=record["device"] and other["group"]!=record["group"],"already reserved")

def settings(vm,record):
    g=record["group"]
    return f"""[Service]
DeviceAllow=/dev/vfio/vfio rw
DeviceAllow=/dev/vfio/{g} rw
LimitMEMLOCK=infinity
ExecStartPre=+/usr/lib/bbhyper/bbhyper-compute pci grant {vm}
BindPaths=-/dev/bbhyper-vfio/{vm}:/dev/vfio/{g}
ExecStopPost=+/usr/lib/bbhyper/bbhyper-compute pci release {vm}
Environment=BBHYPER_VFIO_GROUP={g}
"""

def grant(vm,record):
    require(identify(record["kind"],record["device"])==record,"changed PCI identity")
    exclusive(vm,record)
    source=DEV/"vfio"/str(record["group"])
    info=source.lstat()
    require(stat.S_ISCHR(info.st_mode),"no VFIO group device")
    owner=(RUNTIME/("bbhyper-guest-"+vm)).lstat()
    require(stat.S_ISDIR(owner.st_mode) and owner.st_uid!=0 and owner.st_mode&0o077==0,"invalid guest runtime owner")
    directory=DEV/"bbhyper-vfio"
    directory.mkdir(mode=0o700,exist_ok=True)
    check=directory.lstat()
    require(stat.S_ISDIR(check.st_mode) and check.st_uid==0 and not check.st_mode&0o077,"untrusted lease directory")
    guard_display(vm,record,claim=True)
    node=directory/vm
    node.unlink(missing_ok=True)
    os.mknod(node,stat.S_IFCHR|0o600,info.st_rdev)
    os.chown(node,owner.st_uid,owner.st_gid)

def handle(args):
    vm=args.vm
    require(valid_uuid(vm),"invalid guest")
    path=BASE/(vm+".json")
    service="bbhyper-vm@"+vm+".service"
    drop=UNITS/(service+".d")/"40-bbh-vfio.conf"
    if args.action in ("grant","release"):
        require(os.environ.get("RUNTIME_DIRECTORY")==str(RUNTIME/("bbhyper-guest-"+vm)), "VM service invocation required")
    if args.action=="release":
        (DEV/"bbhyper-vfio"/vm).unlink(missing_ok=True)
        return
    if args.action=="grant":
        grant(vm,json.loads(path.read_text()))
        return
    if args.action=="show":
        print(path.read_text())
        return
    state=subprocess.check_output(["systemctl","show","-p","ActiveState","--value",service],text=True).strip()
    require(state in ("inactive","failed"),"stop VM first")
    if args.action=="detach":
        if path.exists():
            guard_display(vm,json.loads(path.read_text()),claim=True)
        if drop.exists():
            require(drop.read_text()==settings(vm,json.loads(path.read_text())),"drop-in changed")
            drop.unlink()
        (DEV/"bbhyper-vfio"/vm).unlink(missing_ok=True)
        subprocess.run(["systemctl","daemon-reload"],check=True)
        path.unlink(missing_ok=True)
        return
    definition=json.loads((VMS/(vm+".json")).read_text())
    require(definition["id"]==vm and not definition.get("ownership") and not definition.get("incoming"),"dedicated non-clustered VM required")
    require(args.kind in ("vgpu","gpu","vf"),"invalid type")
    record=identify(args.kind,args.device)
    exclusive(vm,record)
    require(not path.exists() or json.loads(path.read_text())==record,"detach old device first")
    require(not drop.exists() or drop.read_text()==settings(vm,record),"drop-in changed")
    save(path,json.dumps(record,sort_keys=True),0o644)
    save(drop,settings(vm,record),0o644)
    subprocess.run(["systemctl","daemon-reload"],check=True)
    print(json.dumps(record))

def create_vgpu(address,subtype,identifier):
    require((address=="mdpy" or re.fullmatch(BDF,address)) and valid_uuid(identifier),"invalid mediated device id")
    require(re.fullmatch(r"[a-zA-Z0-9._-]{1,128}",subtype) and subtype not in (".",".."),"invalid type")
    parent=Path("/sys/class/mdev_bus/mdpy").resolve(strict=True) if address=="mdpy" else PCI/address
    identity=display_identity(parent)
    profile=parent/"mdev_supported_types"/subtype
    require(read(profile/"device_api")=="vfio-pci","unsupported API")
    record=BASE/"mediated"/identifier
    request=dict(subtype=subtype,**identity)
    if record.exists():
        require(json.loads(record.read_text())==request,"different creation request")
    else:
        require(not (MDEV/identifier).exists(),"external mediated device")
        save(record,json.dumps(request))
    if not (MDEV/identifier).exists():
        require(int(read(profile/"available_instances"))>0,"no available instance")
        (profile/"create").write_text(identifier)
    device=identify("vgpu",identifier)
    require(all(device[k]==v for k,v in request.items()),"unexpected instance")
    return device

def remove_vgpu(identifier):
    require(valid_uuid(identifier),"invalid instance id")
    record=BASE/"mediated"/identifier
    request=json.loads(record.read_text())
    for item in BASE.glob("*.json"):
        require(json.loads(item.read_text())["device"]!=identifier,"detach the VM first")
    if (MDEV/identifier).exists():
        device=identify("vgpu",identifier)
        require(all(device[k]==request[k] for k in ("parent","subtype","vendor","model")),"changed instance")
        (MDEV/identifier/"remove").write_text("1")
        require(not (MDEV/identifier).exists(),"device still present")
    record.unlink()

def create_vfs(address,count):
    require(re.fullmatch(BDF,address) and 1<=count<=64,"invalid PF or VF count")
    path=PCI/address
    require(read(path/"class").startswith("0x02") and not (path/"physfn").exists(),"network PF required")
    batch=BASE/"vfs"/address
    if read(path/"sriov_numvfs")!="0":
        records=verified_vfs(address)
        require(len(records)==count,"different VF count")
        return records
    require(int(read(path/"sriov_totalvfs"))>=count,"PF capacity")
    if batch.exists():
        previous=json.loads(batch.read_text())
        require(len(previous)==count and all(r["parent"]==address and r["vendor"]==read(path/"vendor") and
                r["model"]==read(path/"device") for r in previous),"changed PF batch")
    require((path/"iommu_group").exists(),"IOMMU is required")
    reservations=[]
    for item in BASE.glob("*.json"):
        record=json.loads(item.read_text())
        if record["parent"]==address:
            require(record["kind"]=="vf" and record["subtype"] in {f"virtfn{i}" for i in range(count)},"different PF reservation")
            reservations.append(record)
    autoprobe=path/"sriov_drivers_autoprobe"
    old=read(autoprobe)
    require(old in ("0","1"),"unknown VF probe mode")
    if not (PCI.parent/"drivers/vfio-pci").is_dir():
        subprocess.run(["modprobe","vfio-pci"],check=True)
    autoprobe.write_text("0")
    created=[]
    installed=False
    try:
        (path/"sriov_numvfs").write_text(str(count))
        installed=True
        for index in range(count):
            vf=(path/f"virtfn{index}").resolve(strict=True)
            require(re.fullmatch(BDF,vf.name) and not (vf/"driver").exists(),"VF already bound")
            (vf/"driver_override").write_text("vfio-pci")
            (PCI.parent/"drivers_probe").write_text(vf.name)
            created.append(identify("vf",vf.name))
        require(all(r in created for r in reservations),"a reserved VF has changed identity")
        save(batch,json.dumps(created,sort_keys=True))
    except Exception:
        # Only undo the new batch, never an externally created or rebound VF.
        if installed and read(path/"sriov_numvfs")==str(count):
            vfs=[(path/f"virtfn{i}").resolve(strict=True) for i in range(count)]
            if all((vf/"physfn").resolve(strict=True)==path.resolve() and
                   (not (vf/"driver").exists() or (vf/"driver").resolve().name=="vfio-pci") for vf in vfs):
                (path/"sriov_numvfs").write_text("0")
        raise
    finally:
        autoprobe.write_text(old)
    return created

def verified_vfs(address):
    require(re.fullmatch(BDF,address),"invalid PF")
    records=json.loads((BASE/"vfs"/address).read_text())
    path=PCI/address
    require(1<=len(records)<=64 and read(path/"sriov_numvfs")==str(len(records)),"changed VF count")
    for i,record in enumerate(records):
        vf=(path/f"virtfn{i}").resolve(strict=True)
        require(record["parent"]==address and record["subtype"]==f"virtfn{i}" and
                identify("vf",vf.name)==record,"changed VF")
    return records

def remove_vfs(address):
    require(re.fullmatch(BDF,address),"invalid PF")
    batch=BASE/"vfs"/address
    path=PCI/address
    for item in BASE.glob("*.json"):
        require(json.loads(item.read_text())["parent"]!=address,"detach all reservations first")
    if read(path/"sriov_numvfs")!="0":
        verified_vfs(address)
        (path/"sriov_numvfs").write_text("0")
        require(read(path/"sriov_numvfs")=="0","VFs still present")
    batch.unlink(missing_ok=True)

def main():
    require(os.geteuid()==0,"root required")
    parser=argparse.ArgumentParser(prog="bbhyper-compute pci")
    parser.add_argument("action",choices=["attach","detach","show","grant","release","create-vfs","remove-vfs","create-vgpu","remove-vgpu"])
    parser.add_argument("vm")
    parser.add_argument("kind",nargs="?")
    parser.add_argument("device",nargs="?")
    args=parser.parse_args()
    require((args.action=="create-vfs" and args.kind and not args.device) or (args.action in ("attach","create-vgpu") and args.kind and args.device) or (args.action not in ("attach","create-vgpu","create-vfs") and not args.kind),"check attachment arguments")
    BASE.mkdir(mode=0o755,exist_ok=True)
    BASE.chmod(0o755)
    with (BASE/".lock").open("a") as f:
        fcntl.flock(f,fcntl.LOCK_EX)
        if args.action=="create-vgpu":
            print(json.dumps(create_vgpu(args.vm,args.kind,args.device)))
        elif args.action=="remove-vgpu":
            remove_vgpu(args.vm)
        elif args.action=="remove-vfs":
            remove_vfs(args.vm)
        elif args.action=="create-vfs":
            print(json.dumps(create_vfs(args.vm,int(args.kind))))
        else:
            handle(args)

if __name__=="__main__":
    main()

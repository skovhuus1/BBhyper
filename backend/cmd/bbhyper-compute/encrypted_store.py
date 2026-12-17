"""Private encrypted VM datastores. Only allocate new regular files."""
import argparse, base64, fcntl, http.client, json, os, re, secrets, ssl, stat
import subprocess, sys, tempfile, uuid
from pathlib import Path
from urllib.parse import urlsplit

ROOT = Path("/var/lib/bbhyper/encrypted-stores")
VOLUMES = Path("/mnt/bbhyper-backup-volumes")
PROVIDER = Path("/etc/bbhyper/key-provider.json")

def check(condition, reason):
    if not condition:
        raise ValueError(reason)

def run(*args, data=None, descriptors=()):
    r = subprocess.run(args, input=data, stdout=subprocess.PIPE, check=True,
                       pass_fds=descriptors, timeout=180)
    return r.stdout.decode().strip()

def fetch(identifier, version):
    info = PROVIDER.lstat()
    check(info.st_uid == 0 and stat.S_ISREG(info.st_mode) and not info.st_mode & 0o077,
          "key provider settings must be private")
    cfg = json.loads(PROVIDER.read_text())
    url = urlsplit(cfg["endpoint"])
    check(url.scheme == "https" and url.hostname and not url.username and not url.query and
          not url.fragment and re.fullmatch(r"/v1/[a-zA-Z0-9_-]+/data/bbhyper",url.path),
          "invalid KV v2 endpoint")
    conn = http.client.HTTPSConnection(url.hostname, url.port or 443,
        context=ssl.create_default_context(cafile=cfg.get("ca")), timeout=10)
    try:
        conn.request("GET", f"{url.path}/{identifier}?version={version}",
                     headers={"X-Vault-Token":cfg["token"]})
        response = conn.getresponse()
        check(response.status == 200,"key unavailable")
        record = json.loads(response.read(16384))["data"]
        check(record["metadata"]["version"] == version, "key version mismatch")
        key = base64.b64decode(record["data"]["key"],validate=True)
        check(len(key)==32, "expected 32-byte key")
        return key
    finally:
        conn.close()

def persist(path, value):
    with tempfile.NamedTemporaryFile(dir=path.parent, mode="w", delete=False) as out:
        json.dump(value,out)
        out.flush()
        os.fsync(out.fileno())
    os.replace(out.name,path)
    d = os.open(path.parent,os.O_DIRECTORY)
    try:
        os.fsync(d)
    finally:
        os.close(d)

def accepts(image, key, slot):
    try:
        run("cryptsetup","open","--type","luks2","--test-passphrase","--key-slot",str(slot),
            "--key-file","-",image,data=key)
        return True
    except subprocess.CalledProcessError:
        return False

def rotate(image, state, meta, version):
    current = meta["version"]
    if current == version and not meta.get("pending"):
        check(accepts(image,fetch(meta["id"],version),meta["slot"]), "current key rejected")
        return
    check(version > current and meta.get("pending",version)==version, "invalid rotation version")
    old, new = meta["slot"], 1-meta["slot"]
    key = fetch(meta["id"],version)
    slots = json.loads(run("cryptsetup","luksDump","--dump-json-metadata",image))["keyslots"]
    check(set(slots).issubset({"0","1"}),"unmanaged key slots")
    if not meta.get("pending"):
        check(set(slots)=={str(old)},"unexpected key slot")
        previous=fetch(meta["id"],current)
        check(not secrets.compare_digest(previous,key) and accepts(image,previous,old), "invalid rotation keys")
        meta["pending"]=version
        persist(state,meta)
    if str(new) not in slots:
        previous=fetch(meta["id"],current)
        check(not secrets.compare_digest(previous,key),"unchanged key")
        fd=os.memfd_create("bbh-volume-key")
        try:
            check(os.write(fd,key)==32,"short key")
            os.lseek(fd,0,os.SEEK_SET)
            run("cryptsetup","luksAddKey","--batch-mode","--key-file","-","--new-key-slot",str(new),
                image,f"/proc/self/fd/{fd}",data=previous,descriptors=(fd,))
        finally:
            os.close(fd)
    check(accepts(image,key,new), "candidate key rejected")
    if str(old) in slots:
        run("cryptsetup","luksKillSlot","--batch-mode","--key-file","-",image,str(old),data=key)
    slots=json.loads(run("cryptsetup","luksDump","--dump-json-metadata",image))["keyslots"]
    check(set(slots)=={str(new)} and accepts(image,key,new),"rotation needs recovery")
    meta.update(version=version,slot=new)
    del meta["pending"]
    persist(state,meta)

def verify_mapping(device,identifier,image,formatted=True):
    # Without udev, libdevmapper can create a block node directly instead
    # of a /dev/mapper symlink. Both refer to the same kernel device.
    info=device.stat()
    check(stat.S_ISBLK(info.st_mode),"mapper path is not a block device")
    dm=Path("/sys/dev/block")/f"{os.major(info.st_rdev)}:{os.minor(info.st_rdev)}"
    check((dm/"dm/uuid").read_text().startswith("CRYPT-LUKS2-"+identifier.replace("-","")+"-"),"unexpected mapping")
    slaves=list((dm/"slaves").iterdir())
    check(len(slaves)==1 and (slaves[0]/"loop/backing_file").read_text().strip()==str(image),"different backing file")
    if formatted:
        check(run("blkid","-s","UUID","-o","value",device)==identifier,"wrong filesystem")

def prepare_image(directory,identifier,gib,key,device,label):
    candidates=list(directory.glob("unpublished-*.luks"))
    if candidates:
        # Never allocate a second image or run mkfs during recovery. Only
        # promote an unambiguous, fully formatted volume with both UUIDs.
        check(len(candidates)==1,"staging needs inspection")
        staging=candidates[0]
        st=staging.lstat()
        check(re.fullmatch(r"unpublished-[a-f0-9]{32}\.luks",staging.name) and
              stat.S_ISREG(st.st_mode) and st.st_uid==0 and st.st_nlink==1 and
              not st.st_mode&0o077 and st.st_size==gib<<30,"untrusted staging")
        check(run("cryptsetup","luksUUID",staging)==identifier and accepts(staging,key,0),
              "staged key mismatch")
        opened=not device.exists()
        if opened:
            run("cryptsetup","open","--key-file","-",staging,label,data=key)
        try:
            verify_mapping(device,identifier,staging)
        except Exception:
            if opened:
                run("cryptsetup","close",label)
            raise
        run("cryptsetup","close",label)
        return staging
    check(not device.exists(),"mapping already in use")
    space=os.statvfs(ROOT)
    check(space.f_bavail*space.f_frsize>(gib+1)<<30,"insufficient capacity")
    staging=directory/("unpublished-"+secrets.token_hex(16)+".luks")
    with staging.open("xb") as f:
        os.posix_fallocate(f.fileno(),0,gib<<30)
        os.fsync(f.fileno())
    run("cryptsetup","luksFormat","--type","luks2","--batch-mode","--uuid",identifier,
        "--key-file","-",staging,data=key)
    run("cryptsetup","open","--key-file","-",staging,label,data=key)
    try:
        verify_mapping(device,identifier,staging,formatted=False)
        run("mkfs.ext4","-q","-U",identifier,device)
        verify_mapping(device,identifier,staging)
    finally:
        run("cryptsetup","close",label)
    return staging

def operate(action, identifier, version, gib):
    check(str(uuid.UUID(identifier))==identifier, "canonical datastore UUID required")
    ROOT.mkdir(mode=0o700,parents=True,exist_ok=True)
    label="sealed-"+identifier
    mount=VOLUMES/label
    device=Path("/dev/mapper")/label
    directory=ROOT/identifier
    if action=="create":
        check(1<=gib<=16384 and version>0, "positive GiB and key version required")
        key=fetch(identifier,version)
        directory.mkdir(mode=0o700,exist_ok=True)
    for path in (ROOT,directory):
        info=path.lstat()
        check(stat.S_ISDIR(info.st_mode) and info.st_uid==0 and not info.st_mode&0o077,"untrusted storage directory")
    image=directory/"volume.luks"
    state=directory/"state.json"
    with (directory/"lock").open("a") as lock:
        fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
        if action=="create":
            intent=directory/"creating.json"
            request=dict(id=identifier,slot=0,version=version,gib=gib)
            if state.exists():
                check(json.loads(state.read_text())==request,"different creation request")
            else:
                check(not mount.exists() and (not device.exists() or intent.exists() and not image.exists()),"name already in use")
                if intent.exists():
                    check(json.loads(intent.read_text())==request,"different creation request")
                else:
                    check(not image.exists() and not any(directory.glob("unpublished-*.luks")),"volume already exists")
                    persist(intent,request)
                if not image.exists():
                    staging=prepare_image(directory,identifier,gib,key,device,label)
                    os.rename(staging,image)
                    fd=os.open(directory,os.O_DIRECTORY)
                    try: os.fsync(fd)
                    finally: os.close(fd)
                check(image.lstat().st_size==gib<<30 and not image.is_symlink() and
                      run("cryptsetup","luksUUID",image)==identifier and accepts(image,key,0),"creation needs inspection")
                persist(state,request)
            intent.unlink(missing_ok=True)
        meta=json.loads(state.read_text())
        st=image.lstat()
        check(stat.S_ISREG(st.st_mode) and st.st_nlink==1 and st.st_uid==0 and not st.st_mode&0o077,
              "untrusted volume")
        check(meta["id"]==identifier and run("cryptsetup","luksUUID",image)==identifier,"volume identity changed")
        if action=="rotate":
            rotate(image,state,meta,version)
        if action in ("create","open"):
            check(not meta.get("pending"),"resume pending rotation first")
            key=fetch(identifier,meta["version"])
            check(accepts(image,key,meta["slot"]),"unlock rejected")
            if not device.exists():
                run("cryptsetup","open","--key-file","-",image,label,data=key)
        if not device.exists():
            check(not os.path.ismount(mount),"unexpected occupied mountpoint")
        if device.exists():
            verify_mapping(device,identifier,image)
            if os.path.ismount(mount):
                check(mount.stat().st_dev==device.stat().st_rdev,"unexpected mount")
            elif action in ("create","open"):
                mount.mkdir(mode=0o700,parents=True,exist_ok=True)
                check(not mount.is_symlink() and not any(mount.iterdir()),"mountpoint in use")
                run("mount","-t","ext4","-o","nosuid,nodev,noexec",device,mount)
                mount.chmod(0o700)
            if action=="close":
                if os.path.ismount(mount):
                    run("umount",mount)
                run("cryptsetup","close",label)
        import syslog
        syslog.syslog(syslog.LOG_NOTICE, f"BBHyper encrypted-store {action} {identifier} version {meta['version']}")
        return dict(meta,mounted=os.path.ismount(mount),path=str(mount))

def main():
    check(os.geteuid()==0,"root required")
    os.umask(0o077)
    parser=argparse.ArgumentParser(prog="bbhyper-compute encrypted-store")
    parser.add_argument("action",choices=["create","open","close","status","rotate"])
    parser.add_argument("id")
    parser.add_argument("--version",type=int,default=0)
    parser.add_argument("--gib",type=int,default=0)
    args=parser.parse_args()
    check((args.action=="create")==bool(args.gib) and (args.action in ("create","rotate"))==(args.version>0),"check options")
    print(json.dumps(operate(args.action,args.id,args.version,args.gib)))

if __name__=="__main__":
    try:
        main()
    except Exception as exc:
        # Never echo HTTP bodies, headers or key material.
        import traceback
        frames=[frame for frame in traceback.extract_tb(exc.__traceback__) if frame.filename=="<string>"]
        where=f"{frames[-1].name} line {frames[-1].lineno}" if frames else "command"
        print("encrypted datastore operation failed:",type(exc).__name__,where,file=sys.stderr)
        sys.exit(1)

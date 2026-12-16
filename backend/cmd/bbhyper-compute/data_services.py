"""Root-only native BBHyper data services. No user-supplied shell commands."""
import sys, argparse, contextlib, fcntl, hashlib, json, os, re, sqlite3, subprocess, tempfile, time, uuid
from pathlib import Path

BASE = Path("/var/lib/bbhyper/data-services")
CLI = "/usr/lib/bbhyper/bbhyper-compute"
CHUNK = 256 * 1024

def require(condition, reason):
    if not condition:
        raise ValueError(reason)

def name(s):
    require(re.fullmatch(r"[a-z0-9][a-z0-9_-]{0,62}", s), "invalid name")
    return s

def syncdir(path):
    fd = os.open(path, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)

def save(path, data):
    path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(mode="w", encoding="utf-8", dir=path.parent, delete=False) as f:
        try:
            json.dump(data, f, sort_keys=True)
            f.flush()
            os.fsync(f.fileno())
            os.replace(f.name, path)
            syncdir(path.parent)
        finally:
            Path(f.name).unlink(missing_ok=True)

def read(path):
    return json.loads(path.read_text())

@contextlib.contextmanager
def lock(path):
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("a") as f:
        fcntl.flock(f, fcntl.LOCK_NB | fcntl.LOCK_EX)
        yield

class Budget:
    """Atomic per-repository and per-job pacing across processes on one proxy."""
    def __init__(self, repo, job, limits):
        self.repo, self.job = name(repo), name(job)
        self.limits = limits
        for key in ("jobs", "bytes", "ops", "job_bytes", "job_ops"):
            require(type(limits[key]) is int and limits[key] > 0, "positive limits required")
        require(limits["jobs"] <= 256, "too many slots")
        self.directory = BASE / "limits" / repo
        self.directory.mkdir(parents=True, exist_ok=True)
        self.local = 0

    @contextlib.contextmanager
    def acquire(self):
        with lock(self.directory / ("job-" + self.job)), contextlib.ExitStack() as stack:
            for n in range(self.limits["jobs"]):
                try:
                    stack.enter_context(lock(self.directory / str(n)))
                    break
                except BlockingIOError:
                    continue
            else:
                raise ValueError("repository busy")
            with contextlib.closing(sqlite3.connect(self.directory / "budget.db", isolation_level=None)) as db:
                db.execute("CREATE TABLE IF NOT EXISTS budget (id INTEGER PRIMARY KEY, due REAL, boot TEXT)")
                self.db = db
                self.boot = Path("/proc/sys/kernel/random/boot_id").read_text()
                yield self

    def pace(self, size):
        limits = self.limits
        while True:
            self.db.execute("BEGIN IMMEDIATE")
            now = time.monotonic()
            row = self.db.execute("SELECT due FROM budget WHERE id=1 AND boot=?", (self.boot,)).fetchone()
            start = max(now, self.local, row[0] if row else 0)
            if start <= now:
                due = now + max(size / limits["bytes"], 1 / limits["ops"])
                self.local = now + max(size / limits["job_bytes"], 1 / limits["job_ops"])
                self.db.execute("INSERT OR REPLACE INTO budget VALUES(1,?,?)", (due, self.boot))
                self.db.execute("COMMIT")
                return
            self.db.execute("COMMIT")
            time.sleep(start-now)

def media_paths(config):
    paths = {}
    devices = set()
    for label, item in config["volumes"].items():
        root = Path(item)
        require(root.is_mount() and root.resolve() == root, "volume not mounted")
        require((root / ".bbhyper-label").read_text().strip() == name(label), "wrong volume")
        device = root.stat().st_dev
        require(device not in devices and device != Path("/").stat().st_dev, "media must be distinct mounts")
        devices.add(device)
        paths[label] = root
    require(paths, "no volumes")
    return paths

def checksum(path, budget):
    digest = hashlib.sha256()
    with path.open("rb") as f:
        while data := f.read(CHUNK):
            budget.pace(len(data))
            digest.update(data)
    return digest.hexdigest()

def volume_list(config):
    if "drive" not in config:
        return media_paths(config)
    root = Path(config["drive"])
    labels = config["labels"]
    require("volumes" not in config and root.is_absolute() and root!=Path("/") and
            root.resolve()==root and type(labels) is list and 0<len(labels)<=256 and
            len(labels)==len(set(labels)), "invalid removable drive")
    return {name(label):root for label in labels}

@contextlib.contextmanager
def volume(config, paths, label):
    root=paths[label]
    if "drive" not in config:
        yield root
        return
    wait=config.get("wait_seconds",900)
    require(type(wait) is int and 0<=wait<=86400,"invalid media wait")
    deadline=time.monotonic()+wait
    announced=False
    while True:
        if root.resolve()==root and root.is_mount():
            fd=os.open(root,os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW)
            try:
                pinned=Path("/proc/self/fd")/str(fd)
                marker=pinned/".bbhyper-label"
                if (os.fstat(fd).st_dev!=root.parent.stat().st_dev and
                    marker.is_file() and not marker.is_symlink() and marker.stat().st_size<=128 and
                    marker.read_text().strip()==label):
                    yield pinned
                    return
            finally:
                os.close(fd)
        require(time.monotonic()<deadline, "required media unavailable")
        if not announced:
            print("Waiting for mounted volume",label,"at",root,file=sys.stderr,flush=True)
            announced=True
        time.sleep(1)

def verify_part(path,part,budget):
    require(not path.is_symlink() and path.is_file() and path.stat().st_size==part["size"] and
            checksum(path,budget)==part["sha256"],"damaged volume")

def catalog_from_media(config,point,digest):
    paths=volume_list(config)
    with volume(config,paths,config["catalog_label"]) as root:
        path=root/("catalog-"+point+".json")
        require(path.is_file() and not path.is_symlink() and path.stat().st_size<131072,"invalid media catalog")
        entry=read(path)
    require(entry["point"]==point and entry["digest"]==digest,"catalog mismatch")
    labels=[p["label"] for p in entry["volumes"]]
    require(labels and len(labels)==len(set(labels)) and all(x in paths for x in labels)
            and labels[-1]==config["catalog_label"],"wrong media set")
    order=list(paths)
    start=order.index(labels[0])
    require(labels==[order[(start+i)%len(order)] for i in range(len(labels))] and
            type(entry["next"]) is int and entry["next"]==(start+len(labels))%len(order),
            "invalid media rotation")
    return entry

def archive(config, point, digest, source, budget):
    paths = volume_list(config)
    capacity = config["volume_bytes"]
    require(type(capacity) is int and capacity >= CHUNK, "invalid volume capacity")
    labels = list(paths)
    catalog = BASE / "catalog" / name(config["name"])
    record = catalog / (point + ".json")
    with lock(catalog / ".lock"):
        require(not record.exists(), "point already archived")
        cursor = catalog / "next"
        start = read(cursor) if cursor.exists() else 0
        stamp = str(uuid.uuid4())
        save(catalog / "pending",dict(point=point,set=stamp))
        parts = []
        while True:
            data = source.read(CHUNK)
            if not data:
                break
            require(len(parts)<len(labels), "media set full")
            label = labels[(start + len(parts)) % len(labels)]
            with volume(config,paths,label) as root:
                path = root / (stamp + ".bbh")
                size = 0
                sha = hashlib.sha256()
                with path.open("xb") as f:
                    while data:
                        budget.pace(len(data))
                        f.write(data)
                        sha.update(data)
                        size += len(data)
                        if size == capacity:
                            break
                        data = source.read(min(CHUNK, capacity-size))
                    f.flush()
                    os.fsync(f.fileno())
                syncdir(path.parent)
                require(checksum(path, budget) == sha.hexdigest(), "archive readback failed")
                parts.append(dict(label=label, size=size, sha256=sha.hexdigest()))
        require(parts, "empty stream")
        return dict(point=point, digest=digest, volumes=parts, set=stamp,
                    created=int(time.time()), next=(start+len(parts)) % len(labels))

def replay(config, entry, output, budget):
    paths = volume_list(config)
    stamp = str(uuid.UUID(entry["set"]))
    require(stamp == entry["set"] and entry["volumes"], "invalid catalog")
    for part in entry["volumes"]:
        with volume(config,paths,part["label"]) as root:
            path=root/(stamp+".bbh")
            verify_part(path,part,budget)
            with path.open("rb") as f:
                while data := f.read(CHUNK):
                    budget.pace(len(data))
                    output.write(data)

def tape(config, action, point, digest):
    point = str(uuid.UUID(point))
    require(re.fullmatch("[a-f0-9]{64}", digest), "invalid manifest digest")
    repo = name(config["name"])
    catalog = BASE / "catalog" / repo
    record = catalog / (point+".json")
    opts = ["--id",point,"--identity",config["identity"],"--expect-manifest",digest]
    # Only writers update rotation. Readers consume atomically published records.
    writer = lock(catalog / ".operation") if action in ("archive","recover-catalog") or "drive" in config else contextlib.nullcontext()
    with Budget(repo,point,config["limits"]).acquire() as budget, writer:
        pending=catalog / "pending"
        if action == "archive" and pending.exists():
            old=read(pending)
            saved=catalog / (str(uuid.UUID(old["point"]))+".json")
            if not saved.exists():
                if "drive" not in config:
                    for root in media_paths(config).values():
                        (root / (str(uuid.UUID(old["set"]))+".bbh")).unlink(missing_ok=True)
                else:
                    # An interrupted drive may contain the only copy. Preserve it.
                    save(catalog / ("interrupted-"+str(uuid.UUID(old["set"]))+".json"),old)
            else:
                save(catalog / "next",read(saved)["next"])
            pending.unlink()
        if action == "archive":
            require(not record.exists(), "point already archived")
            with subprocess.Popen([CLI,"backup","stream-export","--repository",config["repository"],*opts], stdout=subprocess.PIPE) as proc:
                entry = archive(config,point,digest,proc.stdout,budget)
                require(proc.wait()==0, "export failed")
        elif action=="recover-catalog":
            require(not record.exists(),"point already catalogued")
            entry=catalog_from_media(config,point,digest)
        else:
            entry = read(record)
            require(entry["point"]==point and entry["digest"]==digest, "catalog mismatch")
        args = ["stream-import","--repository",config["restore"]] if action=="restore" else ["stream-verify"]
        with subprocess.Popen([CLI,"backup",*args,*opts], stdin=subprocess.PIPE, stdout=subprocess.DEVNULL) as proc:
            replay(config,entry,proc.stdin,budget)
            proc.stdin.close()
            require(proc.wait()==0,"archive verification failed")
        if action=="recover-catalog":
            # Never move an existing rotation cursor backwards when importing
            # an older point. Rebuild a lost cursor from the verified set.
            if not (catalog/"next").exists():
                save(catalog/"next",entry["next"])
            save(record,entry)
        if action=="archive":
            if "drive" in config:
                with volume(config,volume_list(config),entry["volumes"][-1]["label"]) as root:
                    sidecar=root/("catalog-"+point+".json")
                    require(not sidecar.exists() and not sidecar.is_symlink(),"existing media catalog")
                    save(sidecar,entry)
                    require(read(sidecar)==entry,"catalog verification failed")
            save(record,entry)
            save(catalog / "next",entry["next"])
            pending.unlink()
        return entry

def main():
    require(os.geteuid()==0, "root required")
    os.umask(0o077)
    parser=argparse.ArgumentParser(prog="bbhyper-compute data")
    parser.add_argument("action",choices=["archive","verify","restore","recover-catalog"])
    parser.add_argument("profile")
    parser.add_argument("point")
    parser.add_argument("digest")
    args=parser.parse_args()
    config=read(Path("/etc/bbhyper/data") / (name(args.profile)+".json"))
    print(json.dumps(tape(config,args.action,args.point,args.digest)))

if __name__=="__main__":
    main()

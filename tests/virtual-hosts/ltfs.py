"""Exercise physical media change semantics with LTFS's file backend only."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

root = Path(sys.argv[1])
bin_dir = root/"ltfs-install/bin"
cli = Path("/usr/lib/bbhyper/bbhyper-compute")
assert os.geteuid() == 0 and not cli.exists()
cli.parent.mkdir(parents=True, exist_ok=True)
shutil.copy2(root/"compute", cli)
work = Path(tempfile.mkdtemp())
drive = work/"drive"
drive.mkdir()
config = Path("/etc/bbhyper/data/ci-ltfs.json")
config.parent.mkdir(parents=True, exist_ok=True)
catalog = Path("/var/lib/bbhyper/data-services/catalog/ci-ltfs")
assert not config.exists() and not catalog.exists()
key = work/"recovery.key"
os.umask(0o077)


def run(*args, **kwargs):
    subprocess.run(args, check=True, timeout=90, **kwargs)


def eject():
    if drive.is_mount():
        run("umount", drive)


def load(label):
    assert label in ("first", "last")
    eject()
    run(bin_dir/"ltfs", "-o", "tape_backend=file", "-o", "devname="+str(work/label), drive)
    assert drive.is_mount()


def change(action):
    with subprocess.Popen([cli, "data", action, "ci-ltfs", point, manifest],
                          text=True, stderr=subprocess.PIPE) as proc:
        for line in proc.stderr:
            print(line, end="", flush=True)
            if line.startswith("Waiting for mounted volume "):
                label = line.split()[4]
                load(label)
                assert (drive/".bbhyper-label").read_text().strip() == label
        assert proc.wait(timeout=60) == 0
    eject()


try:
    run(root/"fixture", "-test.v", "-test.run=^TestNativeLTFSFixture$",
        env=dict(os.environ, BBHYPER_TEST_LTFS_FIXTURE=str(work)))
    point, manifest, disk = (work/"expected").read_text().split()
    run(cli, "backup", "offsite-keygen", "--file", key, stdout=subprocess.DEVNULL)
    (work/"restore").mkdir()
    run(cli, "backup", "init", "--repository", work/"restore")
    for label in ("first", "last"):
        media = work/label
        media.mkdir()
        run(bin_dir/"mkltfs", "-e", "file", "-d", media)
        load(label)
        (drive/".bbhyper-label").write_text(label+"\n")
        eject()
    config.write_text(json.dumps(dict(name="ci-ltfs", drive=str(drive), labels=["first", "last", "spare"],
        catalog_label="last", wait_seconds=60, volume_bytes=12582912, identity=str(key),
        repository=str(work/"source"), restore=str(work/"restore"),
        limits=dict(jobs=1, bytes=67108864, ops=1000, job_bytes=33554432, job_ops=500))))
    change("archive")
    (work/"source").rename(work/"disconnected")
    record = (catalog/(point+".json")).read_bytes()
    assert [v["label"] for v in json.loads(record)["volumes"]] == ["first", "last"]
    catalog.rename(catalog.with_name("ci-ltfs-detached"))
    change("recover-catalog")
    assert (catalog/(point+".json")).read_bytes() == record
    assert json.loads((catalog/"next").read_text()) == 2
    change("restore")
    with (work/"restore"/point/"disk.qcow2").open("rb") as f:
        assert hashlib.file_digest(f, "sha256").hexdigest() == disk
    print("BBHYPER_LTFS_RELOAD_OK")
finally:
    eject()

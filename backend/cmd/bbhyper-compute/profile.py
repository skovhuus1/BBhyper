"""Versioned host compliance. Compare again before every approved repair."""
import hashlib
import json
import fcntl
import os
from pathlib import Path
import platform
import re
import subprocess as sp
import sys
import tempfile

def run(*command):
    return sp.run(command, check=True, stdout=sp.PIPE, text=True).stdout.strip()

def inspect(kind, name):
    if kind == "services":
        return run("systemctl", "show", "-p", "ActiveState", "--value", name)
    if kind == "modules":
        return "loaded" if Path("/sys/module", name).is_dir() else "absent"
    if kind == "packages":
        try:
            return run("dpkg-query", "-W", "-f=" + chr(36) + "{Version}", name)
        except sp.CalledProcessError:
            return "absent"
    return platform.release()

def compare(spec):
    if set(spec) - {"revision","services","modules","packages","kernel"} or type(spec["revision"]) != int or spec["revision"]<1:
        raise ValueError("invalid profile revision or fields")
    changes = []
    for kind in ("kernel","packages","modules","services"):
        entries = {"release":spec[kind]} if kind=="kernel" and kind in spec else spec.get(kind,{})
        for name, target in sorted(entries.items()):
            if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_+@.-]{0,127}",name):
                raise ValueError("invalid component")
            if kind=="services" and (not name.endswith(".service") or target not in ("active","inactive")):
                raise ValueError("invalid unit or state")
            if kind=="modules" and (target not in ("loaded","absent") or not re.fullmatch("[a-zA-Z0-9_]+",name)):
                raise ValueError("invalid module")
            if kind in ("kernel","packages") and not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9:+.~_-]*",target):
                raise ValueError("invalid version")
            current = inspect(kind,name)
            if current!=target:
                changes.append([kind,name,current,target])
    return changes

def digest(spec, changes):
    data = [Path("/etc/machine-id").read_text().strip(),spec,changes]
    return hashlib.sha256(json.dumps(data,sort_keys=True).encode()).hexdigest()

def reconcile(spec, approval, state):
    changes = compare(spec)
    token = digest(spec, changes)
    print(json.dumps({"revision":spec["revision"],"changes":changes,"approval":token}),flush=True)
    if not approval:
        return
    if token != approval:
        raise ValueError("host, profile or observations changed; inspect again")
    if state.exists():
        previous=json.loads(state.read_text())
        if previous["revision"]>spec["revision"] or (previous["revision"]==spec["revision"] and previous!=spec):
            raise ValueError("use a higher revision")
    if any(c[0]=="kernel" for c in changes):
        raise ValueError("kernel mismatch requires a signed host update and reboot")
    for kind,name,before,target in changes:
        current=inspect(kind,name)
        if current==target:
            continue
        if current!=before:
            raise ValueError("drift during remediation")
        if kind=="services":
            run("systemctl","start" if target=="active" else "stop",name)
        elif kind=="modules":
            run("modprobe",*(["-r"] if target=="absent" else []),name)
        elif kind=="packages":
            run("apt-get","--no-remove","--no-install-recommends","-y","install",name+"="+target)
    if compare(spec):
        raise ValueError("verification failed; inspect current state before retrying")
    with tempfile.NamedTemporaryFile(mode="w",dir=state.parent,delete=False) as out:
        json.dump(spec,out,sort_keys=True)
        out.flush()
        os.fsync(out.fileno())
    os.replace(out.name,state)
    print(json.dumps({"applied":spec["revision"],"changes":[]}))

if __name__=="__main__":
    with open("/run/bbh-profile.lock","a") as lock:
        fcntl.flock(lock,fcntl.LOCK_EX)
        state=Path("/etc/bbhyper/host-profile.json")
        profile=state if len(sys.argv)==1 else Path(sys.argv[1])
        reconcile(json.loads(profile.read_text()),sys.argv[2] if len(sys.argv)>2 else None,state)

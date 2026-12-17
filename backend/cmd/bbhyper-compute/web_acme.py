"""Opt-in ACME renewal for the BBHyper DNS endpoint. IP enrollment stays pinned."""
import fcntl
import json
import os
from pathlib import Path
import re
import shutil
import socket
import ssl
import subprocess
import sys
import tempfile
import time
from urllib.parse import urlsplit

ROOT = Path("/var/lib/bbhyper/web-acme")
ETC = Path("/etc/bbhyper")
NGINX = ETC / "nginx.conf"
UNITS = Path("/etc/systemd/system")
CLI = "/usr/lib/bbhyper/bbhyper-compute"

def run(*args):
    subprocess.run(args, check=True, stdin=subprocess.DEVNULL)

def atomic(path, value):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as f:
        try:
            f.write(value)
            f.flush()
            os.fsync(f.fileno())
            os.replace(f.name, path)
        finally:
            Path(f.name).unlink(missing_ok=True)

def hostname():
    name = (ETC / "acme-domain").read_text().strip()
    if (len(name) > 253 or "." not in name or name.split(".")[-1].isdigit() or
            not all(re.fullmatch(r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?", label)
                    for label in name.split("."))):
        raise ValueError("one lower-case DNS name required")
    return name

def render(name, directory):
    # Derive the SNI server from this installation's routes, including local policy.
    template = NGINX.read_text()
    include = "    include /var/lib/bbhyper/web-acme/current/*.conf;"
    if template.count(include) != 1 or template.count("    server {") != 1:
        raise ValueError("review the BBHyper nginx configuration before enabling ACME")
    server = template[template.index("    server {"):template.index(include)]
    for old, new in (("server_name _;", "server_name "+name+";"),
                     ("/var/lib/bbhyper/credentials/tls.crt", str(directory/"fullchain.pem")),
                     ("/var/lib/bbhyper/credentials/tls.key", str(directory/"privkey.pem"))):
        if server.count(old) != 1:
            raise ValueError("unsupported server configuration")
        server = server.replace(old, new)
    return server.encode()

def probe(name, expected):
    address = re.search(r"listen ([0-9.]+):443 ssl;", (ETC/"listener.conf").read_text())
    if not address:
        raise ValueError("management IPv4 listener missing")
    context = ssl.create_default_context()
    for _ in range(30):
        try:
            with socket.create_connection((address[1],443),timeout=2) as raw:
                with context.wrap_socket(raw, server_hostname=name) as conn:
                    if conn.getpeercert(binary_form=True) == expected:
                        return
        except OSError:
            pass
        time.sleep(0.25)
    raise RuntimeError("new certificate not confirmed over HTTPS")

def activate(name, source):
    current = ROOT/"current"
    previous = current.resolve() if current.is_symlink() else None
    stage = Path(tempfile.mkdtemp(dir=ROOT,prefix="cert-"))
    link = ROOT/".switch"
    def switch(target):
        link.unlink(missing_ok=True)
        link.symlink_to(target)
        os.replace(link, current)
    try:
        for item in ("privkey.pem","fullchain.pem","chain.pem","cert.pem"):
            atomic(stage/item,(source/item).read_bytes())
        run("openssl","verify","-purpose","sslserver","-verify_hostname",name,
            "-untrusted",stage/"chain.pem",stage/"cert.pem")
        run("openssl","x509","-in",stage/"cert.pem","-checkend","3600","-noout")
        ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER).load_cert_chain(stage/"fullchain.pem",stage/"privkey.pem")
        expected = ssl.PEM_cert_to_DER_cert((stage/"cert.pem").read_text())
        atomic(stage/"web.conf",render(name,stage))
        if previous and (previous/"fullchain.pem").read_bytes()==(stage/"fullchain.pem").read_bytes() and (
                previous/"web.conf").read_bytes()==render(name,previous):
            probe(name,expected)
            return
        switch(stage)
        try:
            run("nginx","-t","-c",NGINX)
            run("systemctl","reload","bbh-web.service")
            probe(name,expected)
        except BaseException:
            if previous:
                switch(previous)
            else:
                current.unlink()
            run("systemctl","reload","bbh-web.service")
            raise
        if previous and previous.parent==ROOT and previous.name.startswith("cert-"):
            shutil.rmtree(previous)
    finally:
        if current.resolve()!=stage:
            shutil.rmtree(stage)

def renew():
    name = hostname()
    options = json.loads((ETC/"acme.json").read_text())
    url = urlsplit(options["directory"])
    if url.scheme!="https" or not url.hostname or url.username or options.get("agree_tos") is not True:
        raise ValueError("HTTPS directory and explicit terms acceptance required")
    render(name,ROOT)
    run("certbot","certonly","--standalone","--preferred-challenges","http",
        "--non-interactive","--agree-tos","--email",options["email"],
        "--server",options["directory"],"--cert-name",name,"-d",name,
        "--config-dir",ROOT/"config","--work-dir",ROOT/"work","--logs-dir",ROOT/"logs",
        "--keep-until-expiring")
    activate(name,ROOT/"config"/"live"/name)
    active = ETC/"acme-active"
    atomic(active,name.encode())
    active.chmod(0o644)

def install():
    for suffix, body in {
        "service": """[Unit]
Description=BBHyper DNS certificate renewal
After=network-online.target bbh-web.service
ConditionPathExists=/etc/bbhyper/acme.json
ConditionPathExists=/etc/bbhyper/acme-domain
[Service]
Type=oneshot
TimeoutStartSec=10min
UMask=0077
PrivateTmp=yes
ProtectHome=yes
ExecStart="""+CLI+" web-acme renew\n",
        "timer": """[Unit]
Description=Check BBHyper DNS certificate twice daily
[Timer]
OnCalendar=*-*-* 00,12:00:00
RandomizedDelaySec=1h
Persistent=true
[Install]
WantedBy=timers.target
""",
    }.items():
        target = UNITS/("bbh-acme."+suffix)
        if target.exists() and target.read_text()!=body:
            raise ValueError("review locally changed unit "+str(target))
        atomic(target,body.encode())
        target.chmod(0o644)
    run("systemctl","daemon-reload")
    run("systemctl","enable","--now","bbh-acme.timer")

def main():
    if os.geteuid()!=0 or sys.argv[1:] not in (["enable"],["renew"],["disable"],["refresh"]):
        raise SystemExit("use web-acme enable|renew|disable as root")
    os.umask(0o077)
    ROOT.mkdir(mode=0o700,parents=True,exist_ok=True)
    with (ROOT/".lock").open("a") as lock:
        fcntl.flock(lock,fcntl.LOCK_EX)
        if sys.argv[1]=="refresh":
            current = (ROOT/"current").resolve(strict=True)
            name = hostname()
            if (ETC/"acme-active").read_text()!=name:
                raise ValueError("ACME name changed, run enable")
            atomic(current/"web.conf",render(name,current))
            return
        if sys.argv[1]=="disable":
            run("systemctl","disable","--now","bbh-acme.timer")
            (ETC/"acme-active").unlink(missing_ok=True)
            (ROOT/"current").unlink(missing_ok=True)
            run("systemctl","reload","bbh-web.service")
            return
        renew()
        if sys.argv[1]=="enable":
            install()

if __name__=="__main__":
    main()

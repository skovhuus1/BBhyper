"""Configure and verify three mTLS-authenticated votes on the isolated ISO lab."""

import base64
import json
import os
from pathlib import Path
import runpy
import shlex
import ssl
import subprocess
from tempfile import TemporaryDirectory
import time
from urllib.error import URLError
from urllib.parse import urlsplit
from uuid import UUID, uuid4


lab = runpy.run_path(str(Path(__file__).with_name("rolling-update-lab-enroll.py")))
ssh = lab["ssh"]
require = lab["require"]
ManagementError = lab["acceptance"]["ManagementError"]
compute = "/usr/lib/bbhyper/bbhyper-compute"


def run(args, *, input=None):
    return subprocess.run([str(arg) for arg in args], input=input, stdout=subprocess.PIPE,
                          text=True, timeout=30, check=True).stdout.strip()


def root(address, *args, input=None):
    return ssh(address, shlex.join(["sudo", "-n", *args]), input=input)


def b64(path):
    return base64.b64encode(path.read_bytes()).decode("ascii")


def authority(directory, name):
    key, cert = directory / (name + ".key"), directory / (name + ".pem")
    run(["openssl", "req", "-new", "-x509", "-newkey", "ed25519", "-noenc", "-days", 2,
         "-subj", f"/CN=BBHyper Lab {name}", "-addext", "basicConstraints=critical,CA:TRUE",
         "-addext", "keyUsage=critical,keyCertSign,cRLSign", "-keyout", key, "-out", cert])
    return cert, key


def certificate(directory, name, ca, principal, usage, address=None):
    key, cert, csr = (directory / (name + ext) for ext in (".key", ".pem", ".csr"))
    ext = directory / (name + ".ext")
    ext.write_text(f"basicConstraints=critical,CA:FALSE\nextendedKeyUsage={usage}\n" +
                   (f"subjectAltName=IP:{address}\n" if address else ""), encoding="ascii")
    run(["openssl", "req", "-new", "-newkey", "ed25519", "-noenc", "-subj", f"/CN={principal}",
         "-keyout", key, "-out", csr])
    run(["openssl", "x509", "-req", "-in", csr, "-CA", ca[0], "-CAkey", ca[1], "-set_serial", uuid4().int,
         "-days", 2, "-extfile", ext, "-out", cert])
    return cert, key


def tls(ca, identity):
    return {"ca": b64(ca[0]), "certificate": b64(identity[0]), "key": b64(identity[1])}


def wait_until(check, message, seconds=75):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            if result := check():
                return result
        except subprocess.CalledProcessError:
            pass
        time.sleep(2)
    raise RuntimeError(message)


def certificate_clock(address, certificates):
    not_before = max(ssl.cert_time_to_seconds(run(
        ["openssl", "x509", "-in", cert, "-noout", "-startdate"],
    ).partition("=")[2]) for cert in certificates)

    def observed_clock():
        now = int(ssh(address, "date -u +%s"))
        return now if now >= not_before else None

    sample = wait_until(
        observed_clock,
        f"The guest clock on {address} did not reach the TLS issuance time", seconds=16,
    )
    require(abs(time.time() - sample) < 30, f"The isolated guest clock differs by more than 30 seconds on {address}")
    return sample


def start_members(directory, nodes, cluster, peer_ca, client_ca):
    peers = [{"name": node, "url": f"https://{address}:2380"} for address, node in nodes.items()]
    for address, node in nodes.items():
        peer = certificate(directory, node + "-peer", peer_ca, node, "serverAuth,clientAuth", address)
        server = certificate(directory, node + "-server", client_ca, node, "serverAuth", address)
        clock = certificate_clock(address, (peer_ca[0], client_ca[0], peer[0], server[0]))
        for ca, identity, purposes in ((peer_ca, peer, ("sslserver", "sslclient")),
                                       (client_ca, server, ("sslserver",))):
            for purpose in purposes:
                run(["openssl", "verify", "-attime", clock, "-purpose", purpose, "-verify_ip", address,
                     "-CAfile", ca[0], identity[0]])
        print("BBHYPER_ROLLING_LAB_QUORUM_TLS_READY", address, flush=True)
        bundle = {"clusterId": cluster, "nodeId": node, "state": "new", "bindAddress": address,
                  "peerUrl": f"https://{address}:2380", "clientUrl": f"https://{address}:2379", "initialPeers": peers,
                  "peerTls": tls(peer_ca, peer), "clientTls": tls(client_ca, server)}
        root(address, compute, "quorum-node", "configure", input=json.dumps(bundle))


def configure_heartbeats(ctl, directory, client_ca, nodes, placement):
    cluster = placement["clusterId"]
    live = f"/bbhyper/v1/liveness/{cluster}/"
    ownership = "/bbhyper/v1/ownership/"
    for address, node in nodes.items():
        identity = certificate(directory, node + "-observer", client_ca, node, "clientAuth")
        certificate_clock(address, (client_ca[0], identity[0]))
        ctl("user", "add", node, "--no-password")
        ctl("role", "add", node)
        ctl("user", "grant-role", node, node)
        ctl("role", "grant-permission", node, "read", ownership)
        for prefix in (ownership + cluster + "/", f"/bbhyper/v1/live-migrations/{cluster}/", live,
                       f"/bbhyper/v1/ha-protection/{cluster}/"):
            ctl("role", "grant-permission", node, "read", prefix, "--prefix=true")
        ctl("role", "grant-permission", node, "readwrite", live + node)
        ctl("role", "grant-permission", node, "readwrite", live + node + "/restart/", "--prefix=true")
        root(address, compute, "vm-ownership-enroll", input=json.dumps({**placement, "nodeId": node,
             "certificates": b64(client_ca[0]), "clientCertificate": b64(identity[0]), "clientKey": b64(identity[1])}))
        root(address, compute, "cluster-ha", "enable-heartbeat")
        boot = ssh(address, "cat /proc/sys/kernel/random/boot_id")

        def healthy():
            status = json.loads(root(address, compute, "cluster-ha", "host-presence", node))
            return status.get("present") and status.get("bootId") == boot

        wait_until(healthy, f"The fresh heartbeat for {address} was not visible")


def configure_management(directory, controller, placement, client_ca, admin):
    cluster = placement["clusterId"]
    admin_bundle = {"quorum.json": json.dumps(placement), "ca.pem": client_ca[0].read_text(),
                    "client.pem": admin[0].read_text(), "client-key.pem": admin[1].read_text()}
    install_admin = """import json, os, sys
from pathlib import Path
os.umask(0o077)
target = Path('/etc/bbhyper/quorum-admin')
target.mkdir(mode=0o700)
for name, data in json.load(sys.stdin).items():
    (target / name).write_text(data)
"""
    root(controller, "python3", "-c", install_admin, input=json.dumps(admin_bundle))
    root(controller, compute, "quorum-node", "migration-grant", "--cluster", cluster)
    root(controller, "install", "-d", "-m", "0700", "-o", "root", "-g", "root", "/etc/bbhyper/credentials")
    key = "/etc/bbhyper/credentials/lab-migration.key.pem"
    request = root(controller, compute, "quorum-node", "migration-request", "--cluster", cluster, "--key", key)
    signer = directory / "bbhyper-compute"
    args = lab["ssh_python"](controller, config_file=os.environ["BBHYPER_LAB_SSH_CONFIG"])
    with signer.open("wb") as target:
        subprocess.run([*args, "cat " + compute], stdout=target, timeout=65, check=True)
    signer.chmod(0o700)
    cert = run([signer, "quorum-node", "migration-sign", "--cluster", cluster, "--ca", client_ca[0],
                "--ca-key", client_ca[1]], input=request + "\n")
    install_management = """import json, os, sys
from pathlib import Path
os.umask(0o077)
config = json.load(sys.stdin)
config['key'] = Path('/etc/bbhyper/credentials/lab-migration.key.pem').read_text()
Path('/etc/bbhyper/credentials/live-migration-quorum.json').write_text(json.dumps(config))
drop_in = Path('/etc/systemd/system/bbh-manager.service.d')
drop_in.mkdir(exist_ok=True, mode=0o755)
(drop_in / '90-bbh-lab-quorum.conf').write_text('[Service]\\n'
    'LoadCredential=live-migration-quorum:/etc/bbhyper/credentials/live-migration-quorum.json\\n'
    'Environment=BBHYPER_LIVE_MIGRATION_QUORUM_FILE=%d/live-migration-quorum\\n')
"""
    root(controller, "python3", "-c", install_management, input=json.dumps({**placement,
         "ca": client_ca[0].read_text(), "certificate": cert + "\n"}))
    root(controller, "systemctl", "daemon-reload")
    root(controller, "systemctl", "restart", "bbh-manager.service")


def confirm_votes(api, host, cluster, voters, visible):
    def observe():
        try:
            quorum, _ = api.request(f"/api/v1/hosts/{host}/quorum")
        except ManagementError as error:
            if error.status in (502, 503, 504):
                return False
            raise
        members = {member["name"]: member for member in quorum.get("members", []) if not member["learner"]}
        contacts = {name for name, member in members.items() if member["contactConfirmed"]}
        leader = any(member["id"] == quorum.get("leaderId") and member["contactConfirmed"] for member in members.values())
        return (quorum["state"] == "confirmed" and quorum["clusterId"] == cluster and leader
                and quorum["voters"] == 3 and quorum["votesRequired"] == 2 and members.keys() == voters and contacts == visible)

    wait_until(observe, f"Unexpected visible quorum votes on {host}: expected {sorted(visible)}")


def stabilize_lab_leader(ctl, endpoint):
    def observe():
        return {row["Endpoint"]: row["Status"] for row in json.loads(ctl("--write-out=json", "endpoint", "status"))}

    states = observe()
    wanted = states[endpoint]["header"]["member_id"]
    leaders = {state["leader"] for state in states.values()}
    require(len(leaders) == 1 and 0 not in leaders, "The voters did not agree on an elected leader")
    if wanted not in leaders:
        ctl("move-leader", f"{wanted:x}")
    wait_until(lambda: {state["leader"] for state in observe().values()} == {wanted},
               "The management quorum member did not become the leader")


def management_ready():
    try:
        return lab["management"]()
    except ManagementError as error:
        if error.status in (502, 503, 504):
            return None
        raise
    except URLError as error:
        if isinstance(error.reason, ssl.SSLError):
            raise
        return None


def main():
    controller = urlsplit(os.environ["BBHYPER_LAB_ORIGIN"]).hostname
    first, last = (os.environ[f"BBHYPER_LAB_{role}"] for role in ("FIRST", "LAST"))
    cluster = str(UUID(os.environ["BBHYPER_LAB_CLUSTER_ID"]))
    last_host = str(UUID(os.environ["BBHYPER_LAB_LAST_HOST"]))
    nodes = {address: str(UUID(root(address, "cat", "/etc/bbhyper-agent/agent-id"))) for address in (controller, first, last)}
    voters = set(nodes.values())
    require(len(nodes) == len(voters) == 3, "The lab needs three different quorum voters")
    endpoints = [f"https://{address}:2379" for address in nodes]
    with TemporaryDirectory(dir=Path(os.environ["BBHYPER_LAB_CA"]).parent) as temp:
        directory = Path(temp)
        peer_ca = authority(directory, "peers")
        client_ca = authority(directory, "clients")
        admin = certificate(directory, "admin", client_ca, "root", "clientAuth")
        start_members(directory, nodes, cluster, peer_ca, client_ca)

        def ctl(*args, addresses=endpoints):
            return run(["etcdctl", "--endpoints=" + ",".join(addresses), "--dial-timeout=3s", "--command-timeout=6s",
                        "--cacert", client_ca[0], "--cert", admin[0], "--key", admin[1], *args])

        def all_healthy():
            ctl("endpoint", "health")
            return True

        wait_until(all_healthy, "Three healthy etcd voters did not come up")
        statuses = json.loads(ctl("--write-out=json", "endpoint", "status"))
        etcd_ids = {row["Status"]["header"]["cluster_id"] for row in statuses}
        require(len(statuses) == 3 and len(etcd_ids) == 1 and 0 not in etcd_ids, "The voters reported different Raft cluster identities")
        placement = {"clusterId": cluster, "etcdClusterId": etcd_ids.pop(), "endpoints": endpoints}
        ctl("user", "add", "root", "--no-password")
        ctl("user", "grant-role", "root", "root")
        ctl("auth", "enable")
        configure_heartbeats(ctl, directory, client_ca, nodes, placement)
        configure_management(directory, controller, placement, client_ca, admin)

        api = wait_until(management_ready, "The management API did not restart with quorum credentials")
        confirm_votes(api, last_host, cluster, voters, voters)
        root(first, "systemctl", "stop", "bbh-quorum.service")
        try:
            confirm_votes(api, last_host, cluster, voters, voters - {nodes[first]})
            key = "/bbhyper-ci/rolling-quorum/" + cluster
            survivors = [endpoints[0], endpoints[-1]]
            ctl("put", key, "majority-retained", addresses=survivors)
            require(ctl("get", key, "--print-value-only", addresses=survivors) == "majority-retained",
                    "Raft did not confirm a write and linearizable read with two of three votes")
            ctl("del", key, addresses=survivors)
        finally:
            root(first, "systemctl", "start", "bbh-quorum.service")
        confirm_votes(api, last_host, cluster, voters, voters)
        stabilize_lab_leader(ctl, endpoints[0])
    print("BBHYPER_ROLLING_LAB_QUORUM_OK", flush=True)


if __name__ == "__main__":
    main()

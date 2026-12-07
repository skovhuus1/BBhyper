"""Prepare a single, self-contained Linux disk for the rolling-update guest."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory
from uuid import UUID


VERSION = "20261001-2618"
IMAGE = f"debian-13-genericcloud-amd64-{VERSION}.qcow2"
URL = f"https://cloud.debian.org/images/cloud/trixie/{VERSION}/{IMAGE}"
SHA512 = ("f46f0671a6e5bdec5291ab8972bae2f10e5408c2f64a74078f11efc2f06a436a9"
          "d0313ed50e0472542eeabf780e9f7c792ac0a314c6c20507fcd9fd81b468c3d")
GUEST_AGENT_URL = ("https://deb.debian.org/debian/pool/main/q/qemu/"
                   "qemu-guest-agent_10.0.13+ds-0+deb13u1_amd64.deb")
GUEST_AGENT_SHA256 = "7d7d6be6a52d6ea21eabdb78f686e4bb886f933171d33f5f3cf3cf2390343abd"
GUEST_IP = "10.77.35.2"
SECONDARY_IP = "10.77.36.2"
RESTORE_IP = "192.0.2.15/24"
GUEST_USER = "bbh-guest"
SEED = "/var/lib/cloud/seed/nocloud"


def guest_mac(vm_id, slot=0):
    port_id = vm_id
    if slot:
        value = bytearray(hashlib.sha256(f"bbhyper-vm-port:{vm_id}:{slot}".encode()).digest()[:16])
        value[6] = value[6] & 15 | 128
        value[8] = value[8] & 63 | 128
        port_id = UUID(bytes=bytes(value))
    digest = hashlib.sha256(f"bbhyper-mac:{port_id}".encode()).digest()
    return (b"\x02" + digest[:5]).hex(":")


def download_verified(url, path, algorithm, digest):
    subprocess.run(["curl", "--fail", "--silent", "--show-error", "--location", "--proto", "=https",
                    "--proto-redir", "=https", "--max-time", "180", "--output", str(path), url], check=True)
    with path.open("rb") as source:
        if hashlib.file_digest(source, algorithm).hexdigest() != digest:
            raise ValueError(f"{path.name} {algorithm} does not match the pinned digest")


def configure_seed(temp, prepared, vm_id, authorized_key, host_key):
    seed = temp / "nocloud"
    seed.mkdir(mode=0o700)
    mac = guest_mac(vm_id)
    secondary_mac = guest_mac(vm_id, 1)
    public_key = host_key.with_suffix(".pub").read_text().strip()
    (seed / "meta-data").write_text(json.dumps({"instance-id": str(vm_id), "local-hostname": "bbh-rolling-guest"}))
    (seed / "network-config").touch()
    user_data = seed / "user-data"
    user_data.write_text("#cloud-config\n" + json.dumps({
        "disable_root": True, "ssh_pwauth": False, "ssh_deletekeys": True,
        "ssh_keys": {"ed25519_private": host_key.read_text(), "ed25519_public": public_key},
        "users": [{"name": GUEST_USER, "shell": "/bin/bash", "lock_passwd": True,
                   "sudo": "ALL=(ALL) NOPASSWD:ALL", "ssh_authorized_keys": [authorized_key]}],
    }) + "\n")
    user_data.chmod(0o600)
    (prepared / "known_hosts").write_text(f"{GUEST_IP} {public_key}\n{SECONDARY_IP} {public_key}\n")
    (prepared / "mac").write_text(mac + "\n")
    (prepared / "secondary-mac").write_text(secondary_mac + "\n")
    (temp / "95-bbh-guest.cfg").write_text("datasource_list: [NoCloud]\nnetwork:\n  config: disabled\n")
    # Keep the original VLANs on their known MACs. The restore profiles run after these.
    source = temp / "08-bbh-source.network"
    secondary = temp / "08-bbh-secondary.network"
    unused = temp / "10-bbh-unused.network"
    restore = temp / "bbh-test-restore-network.py"
    service = temp / "bbh-test-restore-network.service"
    network = "[Network]\nAddress={}\nLinkLocalAddressing=no\nIPv6AcceptRA=no\n"
    source.write_text(f"[Match]\nType=ether\nMACAddress={mac}\n\n" + network.format(GUEST_IP + "/29"))
    secondary.write_text(f"[Match]\nType=ether\nMACAddress={secondary_mac}\n\n" + network.format(SECONDARY_IP + "/29"))
    unused.write_text("[Match]\nType=ether\n\n[Link]\nUnmanaged=yes\n")
    restore.write_text(f"""from hashlib import sha256
from pathlib import Path
from uuid import UUID

# The isolated restore gives its test adapter a MAC derived from its QEMU UUID.
vm_id = UUID(Path('/sys/class/dmi/id/product_uuid').read_text().strip())
digest = sha256(f'bbhyper-mac:{{vm_id}}'.encode()).digest()
mac = (bytes([2]) + digest[:5]).hex(':')
profiles = Path('/run/systemd/network')
profiles.mkdir(parents=True, exist_ok=True)
profile = profiles / '09-bbh-restore.network'
profile.write_text(f'[Match]\\nType=ether\\nMACAddress={{mac}}\\n\\n' + {network.format(RESTORE_IP)!r})
profile.chmod(0o644)
""")
    service.write_text("""[Unit]
Description=Prepare the BBHyper guest restore test network
DefaultDependencies=no
After=local-fs.target
Before=systemd-networkd.service shutdown.target
Conflicts=shutdown.target

[Service]
Type=oneshot
ExecStart=/usr/bin/python3 /usr/local/lib/bbh-test-restore-network.py

[Install]
WantedBy=systemd-networkd.service
""")
    # virt-customize preserves the source mode, and networkd runs as a service user.
    for path in (source, secondary, unused, restore, service):
        path.chmod(0o644)
    return seed


def build(output, vm_id, client_public_key):
    if output.exists():
        raise FileExistsError(output)
    authorized_key = client_public_key.read_text().strip()
    if "\n" in authorized_key or not authorized_key.startswith("ssh-ed25519 "):
        raise ValueError("Provide one Ed25519 SSH client public key")
    with TemporaryDirectory(prefix="bbh-guest-", dir=output.parent) as directory:
        temp = Path(directory)
        prepared = temp / "disk"
        prepared.mkdir(mode=0o700)
        disk = prepared / "guest.qcow2"
        download_verified(URL, disk, "sha512", SHA512)
        agent = temp / "qemu-guest-agent.deb"
        download_verified(GUEST_AGENT_URL, agent, "sha256", GUEST_AGENT_SHA256)
        host_key = temp / "host-key"
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(host_key)], check=True)
        seed = configure_seed(temp, prepared, vm_id, authorized_key, host_key)
        subprocess.run(["virt-customize", "--format", "qcow2", "-a", str(disk), "--no-network",
                        "--mkdir", "/var/lib/cloud/seed", "--copy-in", f"{seed}:/var/lib/cloud/seed",
                        "--chmod", f"0700:{SEED}", "--chmod", f"0600:{SEED}/user-data",
                        "--upload", f"{temp / '95-bbh-guest.cfg'}:/etc/cloud/cloud.cfg.d/95-bbh-guest.cfg",
                        "--mkdir", "/etc/systemd/network",
                        "--upload", f"{temp / '08-bbh-source.network'}:/etc/systemd/network/",
                        "--upload", f"{temp / '08-bbh-secondary.network'}:/etc/systemd/network/",
                        "--upload", f"{temp / '10-bbh-unused.network'}:/etc/systemd/network/",
                        "--mkdir", "/usr/local/lib",
                        "--upload", f"{temp / 'bbh-test-restore-network.py'}:/usr/local/lib/",
                        "--upload", f"{temp / 'bbh-test-restore-network.service'}:/etc/systemd/system/",
                        "--run-command", "systemctl enable systemd-networkd.service bbh-test-restore-network.service",
                        "--upload", f"{agent}:/tmp/qemu-guest-agent.deb",
                        "--run-command", "dpkg -i /tmp/qemu-guest-agent.deb && rm -- /tmp/qemu-guest-agent.deb"],
                       env={**os.environ, "LIBGUESTFS_BACKEND": "direct"}, check=True)
        prepared.rename(output)


if __name__ == "__main__":
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    parser.add_argument("vm_id", type=UUID)
    parser.add_argument("client_public_key", type=Path)
    args = parser.parse_args()
    build(args.output, args.vm_id, args.client_public_key)

"""Host-only network profiles. Run under the BBHyper systemd supervisor."""
import base64
import ipaddress as ip
import json
import os
from pathlib import Path
import re
import signal
import subprocess as sp
import sys
import tempfile

def require(test, message):
    if not test:
        raise ValueError(message)

def name(value):
    require(re.fullmatch(r"[a-zA-Z][a-zA-Z0-9_-]{0,14}", value), "bad link name")
    return value

def asn(value):
    require(isinstance(value, int) and 1 <= value <= 4294967294, "bad ASN")
    return value

def plan(profile, runtime):
    commands, peers = [], []
    bond = profile.get("bond")
    if bond:
        mode = bond["mode"]
        require(mode in ("active-backup", "802.3ad"), "bad bond mode")
        ports = [name(x) for x in bond["ports"]]
        require(len(set(ports)) == len(ports) >= 2, "need distinct ports")
        commands.append(["ip","link","add","bbhbond","type","bond","mode",mode,"miimon","100"] +
                        (["lacp_rate","fast","xmit_hash_policy","layer3+4"] if mode=="802.3ad" else []))
        for port in ports:
            state = json.loads(sp.check_output(["ip","-j","addr","show","dev",port]))[0]
            require(not state["addr_info"] and not state.get("master") and "UP" not in state["flags"],
                    "bond members must be unused and down")
            commands.append(["ip","link","set",port,"master","bbhbond"])
        commands.append(["ip","link","set","bbhbond","up"])
    roles = profile.get("roles", {})
    if roles:
        require(set(roles)=={"management","storage","migration","backup"}, "specify four service networks")
        networks, vlans = [], set()
        for role, config in roles.items():
            addr = ip.IPv4Interface(config["address"])
            tag = int(config["vlan"])
            require(not any(n.overlaps(addr.network) for n in networks), "overlapping service networks")
            require(1<=tag<=4094 and tag not in vlans, "invalid or repeated VLAN")
            networks.append(addr.network)
            vlans.add(tag)
            dev = "bbh-"+role
            commands.extend([["ip","link","add","link","bbhbond" if bond else name(profile["parent"]),"name",dev,"type","vlan","id",str(tag)],
                             ["ip","address","add",str(addr),"dev",dev],["ip","link","set",dev,"up"]])
    for i, peer in enumerate(profile.get("sites", [])):
        dev = "bbhwg"+str(i)
        local,remote = ip.IPv4Interface(peer["local"]),ip.IPv4Address(peer["remote"])
        require(remote in local.network and remote!=local.ip, "invalid peer")
        exported = [str(ip.IPv4Network(x)) for x in peer["export"]]
        accepted = [str(ip.IPv4Network(x)) for x in peer["import"]]
        require(exported and accepted and "0.0.0.0/0" not in exported+accepted, "explicit site networks required")
        key = Path(peer["privateKey"])
        require(key.is_absolute() and key.is_file() and not key.stat().st_mode & 0o077 and key.stat().st_uid==0,"private key must be restricted to root")
        require(len(base64.b64decode(peer["publicKey"],validate=True))==32,"bad public key")
        port = int(peer["port"])
        require(0<port<65536,"bad port")
        endpoint = str(ip.IPv4Address(peer["endpoint"]))+":"+str(port)
        commands.extend([["ip","link","add",dev,"type","wireguard"],
                         ["wg","set",dev,"listen-port",str(port),"private-key",str(key),"peer",peer["publicKey"],
                          "endpoint",endpoint,"allowed-ips",",".join([str(remote)+"/32"]+accepted),"persistent-keepalive","10"],
                         ["ip","addr","add",str(local),"dev",dev],["ip","link","set",dev,"mtu","1400","up"]])
        peers.append(f"""protocol bgp site{i} {{
          local {local.ip} as {asn(peer["localAS"])};
          neighbor {remote} as {asn(peer["remoteAS"])};
          strict bind on; hold time 9; keepalive time 3;
          ipv4 {{
            import filter {{ if net ~ [{', '.join(accepted)}] then accept; reject; }};
            export filter {{ if source = RTS_DEVICE && net ~ [{', '.join(exported)}] then accept; reject; }};
          }};
        }}""")
    if peers:
        cfg = runtime/"bird.conf"
        cfg.write_text(f"""router id {ip.IPv4Address(profile['routerId'])};
          protocol device {{ scan time 1; }}
          protocol direct {{ ipv4; }}
          protocol kernel {{ scan time 1; ipv4 {{ import none; export filter {{ if source = RTS_BGP then accept; reject; }}; }}; }}
          """+"\n".join(peers))
        sp.run(["bird","-p","-c",str(cfg)],check=True)
    require(commands,"empty network profile")
    return commands, bool(peers)

def main(path):
    with tempfile.TemporaryDirectory(prefix="bbh-net-",dir="/run") as folder:
        runtime = Path(folder)
        commands, routing = plan(json.loads(Path(path).read_text()),runtime)
        created, ports, daemon = [], [], None
        signal.signal(signal.SIGTERM,lambda *_: sys.exit(0))
        try:
            for cmd in commands:
                sp.run(cmd,check=True)
                if cmd[:3]==["ip","link","add"]:
                    created.append(cmd[cmd.index("name")+1] if "name" in cmd else cmd[3])
                if "master" in cmd:
                    ports.append(cmd[3])
            if routing:
                daemon = sp.Popen(["bird","-f","-c",str(runtime/"bird.conf"),"-s",str(runtime/"bird.ctl"),"-P",str(runtime/"bird.pid")])
                raise SystemExit(daemon.wait() or 1)
            signal.pause()
        finally:
            if daemon:
                daemon.terminate()
                daemon.wait(timeout=10)
            for dev in reversed(created):
                sp.run(["ip","link","del",dev],check=False)
            for port in ports:
                sp.run(["ip","link","set",port,"down"],check=False)

if __name__=="__main__":
    main(sys.argv[1])

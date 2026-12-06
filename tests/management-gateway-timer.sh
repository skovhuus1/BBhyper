#!/usr/bin/env bash
set -euo pipefail

node=${1:?Use a disposable management test namespace}
[[ $node =~ ^bbh-gateway-node-[0-9]+$ ]]
root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
units="$root/host-os/rootfs/etc/systemd/system"
service=bbh-management-gateway.service
timer=bbh-management-gateway.timer
socket=bbh-management-gateway.socket
rpc=bbh-management-gateway@.service
state=/var/lib/bbhyper/management-gateway
override="/run/systemd/system/$service.d"
rpc_override="/run/systemd/system/$rpc.d"

test ! -e "$state"
test ! -e "$override"
test ! -e "$rpc_override"
test "$(systemctl show -p LoadState --value "$service")" = not-found
test "$(systemctl show -p LoadState --value "$timer")" = not-found
test "$(systemctl show -p LoadState --value "$socket")" = not-found
test ! -e /run/bbh-management-gateway.sock
scratch=$(mktemp -d /run/bbh-gateway-timer.XXXXXXXX)
cleanup() {
    local result=$?
    if ((result)); then
        journalctl --no-pager -u "$service" -u 'bbh-management-gateway@*' -n 30 || true
    fi
    systemctl stop "$socket" "$timer" "$service" || true
    rm -f -- "/run/systemd/system/$service" "/run/systemd/system/$timer" "/run/systemd/system/$socket" \
        "/run/systemd/system/$rpc" "$override/fixture.conf" "$rpc_override/fixture.conf"
    rmdir -- "$override" "$rpc_override" 2>/dev/null || true
    systemctl daemon-reload || true
    rm -rf -- "$scratch"
}
trap cleanup EXIT

install -m 0644 "$units/$service" "$units/$timer" "$units/$socket" "$units/$rpc" /run/systemd/system/
install -m 0755 "$root/host-os/rootfs/usr/lib/bbhyper/bbhyper-management-gateway" "$scratch/gateway"
cat >"$scratch/interfaces" <<'INTERFACES'
auto bbhm0
iface bbhm0 inet static
    address 192.0.2.2/24
    gateway 192.0.2.1
INTERFACES
mkdir -- "$override" "$rpc_override"
cat >"$override/fixture.conf" <<UNIT
[Service]
ExecStart=
ExecStart=/usr/bin/python3 -B $scratch/gateway watchdog
NetworkNamespacePath=/run/netns/$node
BindReadOnlyPaths=$scratch/interfaces:/etc/network/interfaces
UNIT
cat >"$scratch/socket-fixture.py" <<'PY'
import runpy
from pathlib import Path

tool = runpy.run_path(str(Path(__file__).with_name("gateway")))
runtime = tool["manage"].__globals__
command = runtime["command"]
runtime["command"] = lambda *args: "" if args == (
    "/usr/bin/systemctl", "is-active", "--quiet", "networking.service",
) else command(*args)
tool["serve"]()
PY
cat >"$rpc_override/fixture.conf" <<UNIT
[Service]
ExecStart=
ExecStart=/usr/bin/python3 -B $scratch/socket-fixture.py
NetworkNamespacePath=/run/netns/$node
BindPaths=$scratch:/etc/network
ReadWritePaths=$scratch
UNIT
systemctl daemon-reload
systemctl start "$timer" "$socket"

ip netns exec "$node" ping -n -c1 -W1 198.51.100.10
ip netns exec "$node" python3 -B - "$scratch" <<'PY'
import argparse
from pathlib import Path
import runpy
import sys

fixture = Path(sys.argv[1])
tool = runpy.run_path(str(fixture / "gateway"))
runtime = tool["manage"].__globals__
command = runtime["command"]
runtime["INTERFACES"] = fixture / "interfaces"
runtime["DEADLINE"] = 6
runtime["command"] = lambda *args: "" if args == (
    "/usr/bin/systemctl", "is-active", "--quiet", "networking.service",
) else command(*args)
gateway = "192.0.2.99"
plan = tool["manage"](argparse.Namespace(action="preview", gateway=gateway))
result = tool["manage"](argparse.Namespace(action="apply", gateway=gateway, revision=plan["revision"]))
assert result["status"] == "pending", result
PY
if ip netns exec "$node" ping -n -c1 -W1 198.51.100.10; then
    echo "The staged route did not break management connectivity" >&2
    exit 1
fi
for ((attempt=0; attempt<20; attempt++)); do
    if [[ ! -e $state/pending ]]; then
        grep -F '"status": "rolled_back"' "$state/transaction.json"
        grep -Fx '    gateway 192.0.2.1' "$scratch/interfaces"
        ip netns exec "$node" ping -n -c1 -W1 198.51.100.10
        printf 'BBHYPER_MANAGEMENT_GATEWAY_SYSTEMD_TIMER_OK\n'
        break
    fi
    sleep 1
done
if [[ -e $state/pending ]]; then
    echo "The BBHyper timer did not restore the management route" >&2
    exit 1
fi

python3 -B - "$scratch/interfaces" <<'PY'
import json
from pathlib import Path
import socket
import sys
import uuid

operation = str(uuid.uuid4())
def call(action, **fields):
    with socket.socket(socket.AF_UNIX) as connection:
        connection.settimeout(12)
        connection.connect("/run/bbh-management-gateway.sock")
        connection.sendall(json.dumps({"action": action, "id": operation, **fields}).encode() + b"\n")
        with connection.makefile("rb") as stream:
            response = json.loads(stream.readline(4097))
        assert "result" in response, response
        return response["result"]

plan = call("preview", gateway="192.0.2.3")
staged = call("apply", gateway="192.0.2.3", revision=plan["revision"])
assert staged["status"] == "pending" and staged["id"] == operation and staged["origin"] == "controller", staged
assert call("status")["id"] == operation
assert "gateway 192.0.2.1" in Path(sys.argv[1]).read_text()
assert call("confirm")["status"] == "confirmed"
assert "gateway 192.0.2.3" in Path(sys.argv[1]).read_text()
assert call("confirm")["status"] == "confirmed"
print("BBHYPER_MANAGEMENT_GATEWAY_SYSTEMD_SOCKET_OK")
PY
ip netns exec "$node" ping -n -c1 -W1 198.51.100.10

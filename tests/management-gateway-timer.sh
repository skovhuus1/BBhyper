#!/usr/bin/env bash
set -euo pipefail

node=${1:?Use a disposable management test namespace}
[[ $node =~ ^bbh-gateway-node-[0-9]+$ ]]
root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
units="$root/host-os/rootfs/etc/systemd/system"
service=bbh-management-gateway.service
timer=bbh-management-gateway.timer
state=/var/lib/bbhyper/management-gateway
override="/run/systemd/system/$service.d"

test ! -e "$state"
test ! -e "$override"
test "$(systemctl show -p LoadState --value "$service")" = not-found
test "$(systemctl show -p LoadState --value "$timer")" = not-found
scratch=$(mktemp -d /run/bbh-gateway-timer.XXXXXXXX)
cleanup() {
    local result=$?
    if ((result)); then
        journalctl --no-pager -u "$service" -n 25 || true
    fi
    systemctl stop "$timer" "$service" || true
    rm -f -- "/run/systemd/system/$service" "/run/systemd/system/$timer" "$override/fixture.conf"
    rmdir -- "$override" 2>/dev/null || true
    systemctl daemon-reload || true
    rm -rf -- "$scratch"
}
trap cleanup EXIT

install -m 0644 "$units/$service" "$units/$timer" /run/systemd/system/
install -m 0755 "$root/host-os/rootfs/usr/lib/bbhyper/bbhyper-management-gateway" "$scratch/gateway"
cat >"$scratch/interfaces" <<'INTERFACES'
auto bbhm0
iface bbhm0 inet static
    address 192.0.2.2/24
    gateway 192.0.2.1
INTERFACES
mkdir -- "$override"
cat >"$override/fixture.conf" <<UNIT
[Service]
ExecStart=
ExecStart=/usr/bin/python3 -B $scratch/gateway watchdog
NetworkNamespacePath=/run/netns/$node
BindReadOnlyPaths=$scratch/interfaces:/etc/network/interfaces
UNIT
systemctl daemon-reload
systemctl start "$timer"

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
        exit 0
    fi
    sleep 1
done
echo "The BBHyper timer did not restore the management route" >&2
exit 1

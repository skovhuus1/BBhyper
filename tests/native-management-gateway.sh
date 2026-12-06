#!/usr/bin/env bash
set -euo pipefail

test "$(id -u)" -eq 0
root=$(cd -- "$(dirname -- "$0")" && pwd -P)
node="bbh-gateway-node-$$"
router="bbh-gateway-router-$$"
cleanup() {
    ip netns del "$node" 2>/dev/null || true
    ip netns del "$router" 2>/dev/null || true
}
trap cleanup EXIT

ip netns add "$node"
ip netns add "$router"
ip -n "$node" link add bbhm0 type veth peer bbhm1 netns "$router"
ip -n "$node" link set lo up
ip -n "$node" address add 192.0.2.2/24 dev bbhm0
ip -n "$node" link set bbhm0 up
ip -n "$router" link set lo up
ip -n "$router" address add 198.51.100.10/32 dev lo
ip -n "$router" address add 192.0.2.1/24 dev bbhm1
ip -n "$router" address add 192.0.2.3/24 dev bbhm1
ip -n "$router" link set bbhm1 up
ip netns exec "$node" python3 -B "$root/management-gateway-linux.py"
if [[ ${1:-} == --systemd ]]; then
    bash "$root/management-gateway-timer.sh" "$node"
fi

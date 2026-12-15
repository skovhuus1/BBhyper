#!/bin/bash
set -euo pipefail
compute=$1
# Disposable runner only. Target just the container's own host-side veth.
id=$(docker run --network bridge --detach bbh-docker-ci:local)
cleanup() {
    "$compute" network firewall remove
    docker rm -f "$id" >/dev/null
}
trap cleanup EXIT
index=$(docker exec "$id" /busybox cat /sys/class/net/eth0/iflink)
port=$(ip -j link show | python3 -c 'import json,sys; print(next(d["ifname"] for d in json.load(sys.stdin) if d["ifindex"]==int(sys.argv[1])))' "$index")
gateway=$(docker inspect -f '{{.NetworkSettings.Networks.bridge.Gateway}}' "$id")
[[ $port == veth* && -n $gateway ]]
probe() { docker exec "$id" /busybox ping -c 1 -W 1 "$gateway"; }
probe
policy=$(printf '{"version":1,"ports":[{"kind":"container","device":"%s","rules":[{"direction":"out","action":"drop","protocol":"any","peer":"%s/32"}]}]}' "$port" "$gateway")
"$compute" network firewall preview <<< "$policy"
"$compute" network firewall check <<< "$policy"
probe
"$compute" network firewall apply <<< "$policy"
if probe; then exit 1; fi
nft list table netdev bbh_scoped | grep -E 'counter packets [1-9][0-9]* bytes .* drop'
"$compute" network firewall remove
probe
# Verify host direction with a disposable namespace, independent of Docker.
host=bbh-host-$$
peer=bbh-peer-$$
ip netns add "$host"
cleanup_net() {
    ip netns del "$host"
    ip netns del "$peer" || true
    cleanup
}
trap cleanup_net EXIT
ip netns add "$peer"
ip link add testhost netns "$host" type veth peer name testpeer netns "$peer"
ip -n "$host" addr add 192.0.2.1/24 dev testhost
ip -n "$host" link set testhost up
ip -n "$peer" addr add 192.0.2.2/24 dev testpeer
ip -n "$peer" link set testpeer up
host_probe() { ip netns exec "$peer" ping -c1 -W1 192.0.2.1; }
host_probe
ip netns exec "$host" "$compute" network firewall apply <<'JSON'
{"version":1,"ports":[{"kind":"host","device":"testhost","rules":[{"direction":"in","action":"drop","protocol":"any","peer":"192.0.2.2/32"}]}]}
JSON
if host_probe; then exit 1; fi
ip netns exec "$host" nft list table netdev bbh_scoped | grep -E 'counter packets [1-9][0-9]* bytes .* drop'
ip netns exec "$host" "$compute" network firewall remove
host_probe

# The same cluster rule must win over different local allowances on each node.
shared='{"version":1,"cluster":[{"direction":"out","action":"drop","protocol":"any","peer":"192.0.2.0/24"}],"nodes":[
 {"name":"east","host":[{"direction":"out","action":"allow","protocol":"any"}],"ports":[{"kind":"host","device":"testhost"}]},
 {"name":"west","ports":[{"kind":"host","device":"testpeer","rules":[{"direction":"out","action":"allow","protocol":"any"}]}]}
]}'
if ip netns exec "$host" "$compute" network firewall apply --node unknown <<< "$shared"; then exit 1; fi
for action in check apply; do
    ip netns exec "$host" "$compute" network firewall "$action" --node east <<< "$shared"
    ip netns exec "$peer" "$compute" network firewall "$action" --node west <<< "$shared"
    if [[ $action == check ]]; then host_probe; fi
done
if host_probe; then exit 1; fi
if ip netns exec "$host" ping -c1 -W1 192.0.2.2; then exit 1; fi
for ns in "$host" "$peer"; do
    ip netns exec "$ns" nft list table netdev bbh_scoped | grep -E 'counter packets [1-9][0-9]* bytes .* drop'
    ip netns exec "$ns" "$compute" network firewall remove
done
host_probe

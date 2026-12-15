#!/bin/bash
set -euo pipefail
compute=$(realpath "$1")
base=$(mktemp -d)
chmod 755 "$base"
prefix=bbhev-$$
nodes=()
cleanup() {
    for n in "${nodes[@]}"; do
        ip netns pids "$n" | xargs -r kill || true
        ip netns del "$n" || true
    done
    rm -rf -- "$base"
}
trap cleanup EXIT
modprobe vxlan
mkdir -p /run/frr
for index in 1 2 3 4 5; do
    n=$prefix-$index
    ip netns add "$n"
    nodes+=("$n")
    ip -n "$n" link set lo up
done
ip link add underlay netns "$prefix-1" type veth peer name underlay netns "$prefix-2"
node() {
    local ns=$prefix-$1
    shift
    ip netns exec "$ns" "$@"
}
frr() {
    local index=$1
    shift
    node "$index" unshare -m --propagation private bash -ec '
        mount --bind "$1" /run/frr
        shift
        exec "$@"
    ' _ "$base/$index" "$@"
}
gateway() {
    local index=$1 vni=$2 action=$3
    node "$index" "$compute" network evpn "$action" --vni "$vni" --asn 65020 --local "192.0.2.$index" --peer "192.0.2.$((3-index))"
}
for i in 1 2; do
    node "$i" ip link set underlay mtu 1600 up
    node "$i" ip addr add "192.0.2.$i/30" dev underlay
done
for i in 1 2; do
    install -d -o frr -g frr -m 755 "$base/$i"
    gateway "$i" 7020 config > "$base/$i/bgp.conf"
    gateway "$i" 7020 up
    if gateway "$i" 7020 up; then exit 1; fi
    frr "$i" /usr/lib/frr/zebra -d -f /dev/null
    frr "$i" /usr/lib/frr/bgpd -d -f /run/frr/bgp.conf
done
gateway 2 7030 up
for guest in 3 4 5; do
    i=2
    vni=7020
    if [[ $guest == 3 ]]; then i=1; fi
    if [[ $guest == 5 ]]; then vni=7030; fi
    ip link add "port$guest" netns "$prefix-$i" type veth peer name eth0 netns "$prefix-$guest"
    node "$i" ip link set "port$guest" master "bbebr$vni" up
    node "$guest" ip link set eth0 address "02:00:00:00:00:0$guest" up
    node "$guest" ip addr add "198.51.100.$guest/24" dev eth0
done
for attempt in {1..35}; do
    if node 3 ping -c1 -W1 198.51.100.4 >/dev/null; then break; fi
done
frr 1 vtysh -c 'show bgp l2vpn evpn'
node 3 ping -c2 -W2 198.51.100.4
node 4 ping -c1 -W2 198.51.100.3
if node 3 ping -c2 -W1 198.51.100.5; then exit 1; fi
for i in 1 2; do
    frr "$i" vtysh -c 'show bgp l2vpn evpn' > "$base/routes"
    cat "$base/routes"
    grep -Fq '[3]:' "$base/routes"
    grep -Fq "[2]:[0]:[48]:[02:00:00:00:00:0$((5-i))]" "$base/routes"
    node "$i" bridge fdb show dev bbevx7020 > "$base/fdb"
    cat "$base/fdb"
    grep -F "02:00:00:00:00:0$((5-i))" "$base/fdb" | grep -F "dst 192.0.2.$((3-i))"
    if grep -Fq '02:00:00:00:00:05' "$base/fdb"; then exit 1; fi
done
for i in 1 2; do
    if gateway "$i" 7020 down; then exit 1; fi
    node "$i" ip link del "port$((i+2))"
    gateway "$i" 7020 down
done
echo BBHYPER_EVPN_ROUTES_OK

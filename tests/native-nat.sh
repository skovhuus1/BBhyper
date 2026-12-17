#!/bin/bash
# Disposable GitHub runner only. Neither endpoint has an uplink to the host LAN.
set -euo pipefail
[[ $EUID = 0 && -x /usr/lib/bbhyper/bbhyper-compute ]]
work=$(mktemp -d)
before=$(ip -4 route show default)
cleanup(){
    for ns in bbhprobe bbhother; do
        ovs-vsctl --if-exists del-port "$ns" || :
        ip netns del "$ns" || :
    done
    rm -f "$work/dhcp"
    rmdir "$work"
}
trap cleanup EXIT
cat > "$work/dhcp" <<'HOOK'
#!/bin/bash
set -eu
case "$1" in
bound|renew)
    [[ $ip = 172.30.254.* && $router = 172.30.254.2 && $dns = 172.30.254.3 ]]
    ip addr replace "$ip/24" dev "$interface"
    ip route replace default via "$router"
    echo "DHCP $ip gateway $router DNS $dns"
    ;;
esac
HOOK
chmod 755 "$work/dhcp"
compute=/usr/lib/bbhyper/bbhyper-compute
"$compute" network internet install
ready(){
    for _ in {1..50}; do
        if systemctl is-active --quiet bbh-guest-internet && test -s /run/bbhyper-guest-internet/ready; then return; fi
        sleep 0.3
    done
    journalctl -u bbh-guest-internet --no-pager -n 25
    exit 1
}
ready
port=$(ovs-vsctl --data=bare --no-headings --columns=name find Port external_ids:bbhyper-vm=guest-internet)
vlan=$(ovs-vsctl get Port "$port" tag)
(( vlan > 0 && vlan <= 4094 ))
for ns in bbhprobe bbhother; do
    tag=$vlan
    if [[ $ns == bbhother ]]; then tag=$((vlan%4094+1)); fi
    ip netns add "$ns"
    ip link add "$ns" type veth peer name eth0 netns "$ns"
    ip link set "$ns" up
    ip -n "$ns" link set lo up
    ip -n "$ns" link set eth0 up
    ovs-vsctl add-port bbhyper-sw0 "$ns" vlan_mode=access tag="$tag"
done
probe(){
    ip netns exec bbhprobe busybox udhcpc -f -q -n -t 5 -T 2 -i eth0 -s "$work/dhcp"
    ip -n bbhprobe route show default | grep -F 'via 172.30.254.2'
    ipaddr=$(ip netns exec bbhprobe dig +tries=3 +time=4 +short @172.30.254.3 deb.debian.org A | grep -E '^[0-9.]+$' | head -1)
    ip netns exec bbhprobe curl -4 --noproxy '*' --resolve "deb.debian.org:443:$ipaddr" -fsSI --retry 2 --max-time 20 https://deb.debian.org/debian/ >/dev/null
    [[ $(ip -4 route show default) = "$before" ]]
    echo "VLAN $vlan DHCP DNS HTTPS and host route OK"
}
probe
if ip netns exec bbhother busybox udhcpc -f -q -n -t 2 -T 2 -i eth0 -s "$work/dhcp"; then
    echo "NAT lease leaked to another VLAN"; exit 1
fi
ip -n bbhother addr add 172.30.254.77/24 dev eth0
if ip netns exec bbhother dig +tries=1 +time=2 @172.30.254.3 deb.debian.org; then
    echo "DNS leaked to another VLAN"; exit 1
fi
systemctl restart bbh-guest-internet
ready
ip -n bbhprobe addr flush dev eth0
probe
echo BBHYPER_NAT_RESTART_AND_ISOLATION_OK

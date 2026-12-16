#!/bin/bash
set -euo pipefail
tmp=$(mktemp -d)
a=bbha-$$
b=bbhb-$$
cleanup(){
 for n in "$a" "$b";do
  ip netns pids "$n" | xargs -r kill || true
  ip netns del "$n"
 done
 rm -rf "$tmp"
}
trap cleanup EXIT
modprobe bonding
modprobe wireguard
for n in "$a" "$b";do
 ip netns add "$n"
 ip -n "$n" link set lo up
done
for port in link1 link2 wan1 wan2;do
 ip link add "$port" netns "$a" type veth peer name "$port" netns "$b"
done
for mode in active-backup 802.3ad;do
 i=0
 for n in "$a" "$b";do
  i=$((i+1))
  cat > "$tmp/$n" <<EOF
{"bond":{"ports":["link1","link2"],"mode":"$mode"},"roles":{
"management":{"address":"10.1.0.$i/24","vlan":101},"storage":{"address":"10.2.0.$i/24","vlan":102},
"migration":{"address":"10.3.0.$i/24","vlan":103},"backup":{"address":"10.4.0.$i/24","vlan":104}}}
EOF
  ip netns exec "$n" python3 network-engine/fabric.py "$tmp/$n" &
  if [ "$i" = 1 ];then p1=$!;else p2=$!;fi
 done
 sleep 7
 i=0
 for role in management storage migration backup;do
  i=$((i+1))
  ip -n "$a" route get "10.$i.0.2" | grep "dev bbh-$role"
  ip netns exec "$a" ping -i 0.1 -c 4 -w 6 "10.$i.0.2"
  ip -n "$a" -j -s link show "bbh-$role" | python3 -c 'import json,sys; assert json.load(sys.stdin)[0]["stats64"]["tx"]["packets"]>=4'
 done
 if [ "$mode" = active-backup ];then
  ip netns exec "$b" env BBH_TEST_NETWORK_ROLE=listen BBH_TEST_CA="$tmp/ca" "$1" -test.run '^TestServiceNetworks$' &
  listener=$!
  for retry in {1..50};do [ ! -s "$tmp/ca" ] || break; sleep .1; done
  ip netns exec "$a" env BBH_TEST_NETWORK_ROLE=probe BBH_TEST_CA="$tmp/ca" "$1" -test.run '^TestServiceNetworks$' -test.v
  kill "$listener"
  wait "$listener" || true
 fi
 ip netns exec "$a" ping -i 0.1 -c 100 10.1.0.2 > "$tmp/ping" &
 traffic=$!
 sleep 1
 ip -n "$b" link set link1 down
 sleep 2
 ip -n "$b" link set link1 up
 wait "$traffic"
 tail -3 "$tmp/ping"
 awk '/packets transmitted/ {exit ($4 < 60)}' "$tmp/ping"
 ip netns exec "$a" cat /proc/net/bonding/bbhbond | tee "$tmp/bond"
 test "$(grep -c 'MII Status: up' "$tmp/bond")" -ge 3
 kill "$p1" "$p2"
 wait "$p1";wait "$p2"
done
umask 077
for i in 1 2;do
 wg genkey > "$tmp/key$i"
 wg pubkey < "$tmp/key$i" > "$tmp/pub$i"
done
i=0
for n in "$a" "$b";do
 i=$((i+1))
 j=$((3-i))
 ip -n "$n" link add site type dummy
 ip -n "$n" link set site up
 ip -n "$n" address add "10.10.$i.1/24" dev site
 ip -n "$n" address add "10.20.$i.1/24" dev site
 echo "{\"routerId\":\"10.10.$i.1\",\"sites\":[" > "$tmp/$n"
 for k in 1 2;do
  ip -n "$n" link set "wan$k" up
  ip -n "$n" address add "192.0.$k.$i/24" dev "wan$k"
  if [ "$k" = 2 ];then echo , >> "$tmp/$n";fi
  cat >> "$tmp/$n" <<EOF
{"local":"172.16.$k.$i/30","remote":"172.16.$k.$j","port":5182$k,"privateKey":"$tmp/key$i",
"publicKey":"$(cat "$tmp/pub$j")","endpoint":"192.0.$k.$j","localAS":6500$i,"remoteAS":6500$j,
"export":["10.10.$i.0/24","10.20.$i.0/24"],"import":["10.10.$j.0/24"]}
EOF
 done
 echo ']}' >> "$tmp/$n"
 ip netns exec "$n" python3 network-engine/fabric.py "$tmp/$n" &
done
probe(){
 for attempt in {1..35};do
  if ip netns exec "$a" ping -I 10.10.1.1 -W 1 -c 1 10.10.2.1;then return 0;fi
  sleep 1
 done
 return 1
}
probe
if ip -n "$a" route get 10.20.2.1;then exit 1;fi
used=$(ip -n "$a" route get 10.10.2.1 | awk '/dev bbhwg/{for(i=1;i<=NF;i++)if($i=="dev")print $(i+1)}')
case "$used" in bbhwg0) port=wan1;; bbhwg1) port=wan2;; *) exit 1;; esac
ip -n "$a" link set "$port" down
sleep 13
probe
ip -n "$a" route get 10.10.2.1 | grep 'dev bbhwg' | grep -v "$used"
ip netns exec "$a" wg show all transfer

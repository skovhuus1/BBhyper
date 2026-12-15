#!/usr/bin/env bash
set -euo pipefail

compute=$1
operation=$(cat /proc/sys/kernel/random/uuid)
test "$(id -u)" -eq 0
test -c /dev/kvm
scratch=$(mktemp -d)
suffix=${scratch##*.}
side_a=bbhyper-a-$suffix
side_b=bbhyper-b-$suffix
guests=()
nodes=()

cleanup() {
    result=$?
    if (( result != 0 )); then
        for line in "$scratch"/*/*.log; do
            test -f "$line" && tail -35 "$line"
        done
    fi
    for side in "${nodes[@]}"; do
        ip netns pids "$side" | xargs -r kill 2>/dev/null || true
        ip netns del "$side" || true
    done
    for id in "${guests[@]}"; do
        rm -rf -- "/run/bbhyper-guest-$id" "/var/lib/bbhyper-guest-$id"
    done
    rm -rf -- "$scratch"
}
trap cleanup EXIT

on_node() {
    local side=$1
    shift
    ip netns exec "$side" unshare --mount --propagation private /bin/sh -eu -c '
        store=$1
        shift
        mount --bind "$store/run" /run/openvswitch
        mount --bind "$store/groups" /etc/bbhyper/networks
        mount --bind "$store/vms" /etc/bbhyper/vms
        exec "$@"
    ' _ "$scratch/$side" "$@"
}

start_switch() {
    local side=$1 base=$scratch/$1
    on_node "$side" ovs-vswitchd --detach --pidfile --log-file="$base/vswitchd.log" unix:/run/openvswitch/db.sock
}

modprobe vxlan
for side in "$side_a" "$side_b"; do
    ip netns add "$side"
    nodes+=("$side")
    mkdir -p "$scratch/$side"/{groups,run,vms}
    ovsdb-tool create "$scratch/$side/conf.db" /usr/share/openvswitch/vswitch.ovsschema
done
ip link add bbh-underlay-a netns "$side_a" type veth peer name bbh-underlay-b netns "$side_b"
ip -n "$side_a" addr add 192.0.2.1/30 dev bbh-underlay-a
ip -n "$side_b" addr add 192.0.2.2/30 dev bbh-underlay-b
ip -n "$side_a" -6 addr add fd42:bb::1/64 dev bbh-underlay-a nodad
ip -n "$side_b" -6 addr add fd42:bb::2/64 dev bbh-underlay-b nodad
ip -n "$side_a" link set dev bbh-underlay-a mtu 1600 up
ip -n "$side_b" link set dev bbh-underlay-b mtu 1600 up

for side in "$side_a" "$side_b"; do
    ip -n "$side" link set dev lo up
    on_node "$side" ovsdb-server --detach --pidfile --remote=punix:/run/openvswitch/db.sock "$scratch/$side/conf.db"
    on_node "$side" ovs-vsctl --no-wait init
    on_node "$side" ovs-vsctl --no-wait set Open_vSwitch . other_config:n-handler-threads=1 other_config:n-revalidator-threads=1
    start_switch "$side"
    if (( $# == 3 )); then
        on_node "$side" env BBHYPER_TEST_SHARED_GROUP="$operation" BBHYPER_TEST_PHASE=create "$2" -test.v -test.run '^TestNativeSharedGroup$'
    else
        on_node "$side" "$compute" network define --vlan 203 --name "Linked guests"
    fi
    on_node "$side" "$compute" network define --vlan 204 --name "Isolated guests"
done

on_node "$side_a" "$compute" network vxlan preview --vlan 203 --vni 74203 --local 192.0.2.1 --peer 192.0.2.2 > "$scratch/plan-a"
on_node "$side_b" "$compute" network vxlan preview --vlan 203 --vni 74203 --local 192.0.2.2 --peer 192.0.2.1 > "$scratch/plan-b"
if on_node "$side_a" ovs-vsctl br-exists bbhyper-sw0; then
    echo "Preview created a switch" >&2
    exit 1
fi

ip -n "$side_a" link set dev bbh-underlay-a mtu 1500
if on_node "$side_a" "$compute" network vxlan apply --plan "$scratch/plan-a"; then
    echo "Apply accepted the reduced MTU" >&2
    exit 1
fi
ip -n "$side_a" link set dev bbh-underlay-a mtu 1600
ip -n "$side_a" route replace 192.0.2.2/32 dev bbh-underlay-a mtu 1500
if on_node "$side_a" "$compute" network vxlan preview --vlan 203 --vni 74203 --local 192.0.2.1 --peer 192.0.2.2; then
    echo "Preview accepted the reduced route MTU" >&2
    exit 1
fi
ip -n "$side_a" route del 192.0.2.2/32 dev bbh-underlay-a
on_node "$side_a" "$compute" network vxlan apply --plan "$scratch/plan-a" > "$scratch/undo-a"
on_node "$side_b" "$compute" network vxlan apply --plan "$scratch/plan-b" > "$scratch/undo-b"
on_node "$side_a" "$compute" network vxlan apply --plan "$scratch/plan-a"
on_node "$side_a" ovs-vsctl set Interface bbx203 options:in_key=123
if on_node "$side_a" "$compute" network vxlan preview --vlan 203 --remove; then
    echo "Preview accepted VXLAN options inconsistent with the managed VNI" >&2
    exit 1
fi
on_node "$side_a" ovs-vsctl remove Interface bbx203 options in_key
if on_node "$side_a" "$compute" network vxlan preview --vlan 204 --vni 74203 --local 192.0.2.1 --peer 192.0.2.2; then
    echo "A different port group received the same VNI" >&2
    exit 1
fi
on_node "$side_a" "$compute" network vxlan preview --vlan 204 --vni 74204 --local fd42:bb::1 --peer fd42:bb::2 > "$scratch/plan-a2"
on_node "$side_b" "$compute" network vxlan preview --vlan 204 --vni 74204 --local fd42:bb::2 --peer fd42:bb::1 > "$scratch/plan-b2"
on_node "$side_a" "$compute" network vxlan apply --plan "$scratch/plan-a2" > "$scratch/undo-a2"
on_node "$side_b" "$compute" network vxlan apply --plan "$scratch/plan-b2" > "$scratch/undo-b2"

on_node "$side_a" ovs-appctl -t ovs-vswitchd exit
start_switch "$side_a"
test "$(on_node "$side_a" ovs-vsctl get Port bbx203 tag)" = 203

launch_guest() {
    local side=$1 name=$2
    guest=$(on_node "$side" "$compute" define --name "$name" --vcpus 1 --ram 384 --disk 1 \
        --iso "$name.iso" --network-vlan "$3" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
    [[ $guest =~ ^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$ ]]
    guests+=("$guest")
    local state=/var/lib/bbhyper-guest-$guest run=/run/bbhyper-guest-$guest
    install -d -m 0700 "$state"
    install -d -m 0700 -o 65532 -g 65532 "$run"
    on_node "$side" env RUNTIME_DIRECTORY="$run" "$compute" network-up "$guest"
    on_node "$side" env STATE_DIRECTORY="$state" RUNTIME_DIRECTORY="$run" "$compute" run "$guest" \
        > "$scratch/$side/$name.log" 2>&1 &
}

expect_serial() {
    python3 - "$1" "$2" <<'PY'
import socket
import sys
import time

deadline = time.monotonic() + 55
path = f"/run/bbhyper-guest-{sys.argv[1]}/serial.sock"
while time.monotonic() < deadline:
    with socket.socket(socket.AF_UNIX) as conn:
        try:
            conn.connect(path)
        except (FileNotFoundError, ConnectionRefusedError):
            time.sleep(.25)
            continue
        conn.settimeout(1)
        pending = b""
        while time.monotonic() < deadline:
            try:
                data = conn.recv(4096)
            except TimeoutError:
                continue
            if not data:
                break
            pending += data
            while b"\n" in pending:
                line, pending = pending.split(b"\n", 1)
                marker = line.strip()
                if marker.startswith(b"BBHYPER_VLAN_"):
                    print(marker.decode())
                    sys.exit(0 if marker.decode() == sys.argv[2] else 1)
raise SystemExit(f"Guest did not report {sys.argv[2]}")
PY
}

launch_guest "$side_b" probe-isolated 204
expect_serial "$guest" BBHYPER_VLAN_READY
launch_guest "$side_b" probe-peer 203
expect_serial "$guest" BBHYPER_VLAN_READY
launch_guest "$side_a" probe-source 203
expect_serial "$guest" BBHYPER_VLAN_ISOLATED
on_node "$side_a" ovs-vsctl -- add-port bbhyper-sw0 bbhvxprobe -- set Port bbhvxprobe vlan_mode=access tag=204 \
    -- set Interface bbhvxprobe type=internal
ip -n "$side_a" addr add 10.76.0.5/24 dev bbhvxprobe
ip -n "$side_a" link set dev bbhvxprobe up
ip netns exec "$side_a" ping -n -c 3 -W 2 -M do -s 1472 10.76.0.4
echo BBHYPER_VXLAN_IPV6_OK

check_counters() {
    local side=$1
    for ((attempt=0; attempt<12; attempt++)); do
        on_node "$side" "$compute" network vxlan status --vlan 203 > "$scratch/observation"
        if python3 -c 'import json,sys; v=json.load(sys.stdin); sys.exit(not (
          v["state"] == "ready" and v["binding"]["vni"] == 74203 and v["underlay"]["mtu"] == 1600
          and int(v.get("rxPackets", 0)) > 0 and int(v.get("txPackets", 0)) > 0))' < "$scratch/observation"; then
            return 0
        fi
        sleep 1
    done
    cat "$scratch/observation" >&2
    return 1
}
check_counters "$side_a"
check_counters "$side_b"
ip -n "$side_a" link set dev bbh-underlay-a mtu 1500
on_node "$side_a" "$compute" network vxlan status --vlan 203 > "$scratch/observation"
grep -q '"state":"underlay_fault"' "$scratch/observation"
grep -q '"mtu":1500' "$scratch/observation"
ip -n "$side_a" link set dev bbh-underlay-a mtu 1600
ip -n "$side_b" link set dev bbh-underlay-b down
for ((attempt=0; attempt<12; attempt++)); do
    on_node "$side_a" "$compute" network vxlan status --vlan 203 > "$scratch/observation"
    if grep -q '"linkDown":true' "$scratch/observation"; then
        break
    fi
    sleep .25
done
grep -q '"state":"underlay_fault"' "$scratch/observation"
grep -q '"linkDown":true' "$scratch/observation"
ip -n "$side_b" link set dev bbh-underlay-b up
for ((attempt=0; attempt<12; attempt++)); do
    on_node "$side_a" "$compute" network vxlan status --vlan 203 > "$scratch/observation"
    if grep -q '"state":"ready"' "$scratch/observation"; then
        break
    fi
    sleep .25
done
grep -q '"state":"ready"' "$scratch/observation"
echo BBHYPER_VXLAN_LINK_STATE_OK

on_node "$side_a" "$compute" network vxlan apply --plan "$scratch/undo-a"
on_node "$side_b" "$compute" network vxlan apply --plan "$scratch/undo-b"
on_node "$side_a" "$compute" network vxlan apply --plan "$scratch/undo-a2"
on_node "$side_b" "$compute" network vxlan apply --plan "$scratch/undo-b2"
for side in "$side_a" "$side_b"; do
    test -z "$(on_node "$side" ovs-vsctl --if-exists get Port bbx203 name)"
    test -z "$(on_node "$side" ovs-vsctl --if-exists get Port bbx204 name)"
    on_node "$side" ovs-vsctl list-ports bbhyper-sw0 | grep -q '^bbv'
    on_node "$side" "$compute" network vxlan status --vlan 203 | grep -q '"state":"absent"'
done
echo BBHYPER_VXLAN_STATUS_OK
echo BBHYPER_VXLAN_KVM_OK

if (( $# == 3 )); then
    ip link add bbhtrunk netns "$side_a" type veth peer name bbhtrunk netns "$side_b"
    for phase in before after; do
        for side in "$side_a" "$side_b"; do
            if [[ $phase == after ]]; then
                on_node "$side" ovs-appctl -t ovs-vswitchd exit
                start_switch "$side"
            fi
            on_node "$side" env BBHYPER_TEST_SHARED_GROUP="$operation" "$2" -test.v -test.run '^TestNativeSharedGroup$'
            on_node "$side" env BBHYPER_TEST_SHARED_GROUP="$operation" BBHYPER_TEST_PHASE="$phase" "$3" -test.v -test.run '^TestNativeSharedTrunk$'
        done
        launch_guest "$side_a" "probe-$phase" 203
        expect_serial "$guest" BBHYPER_VLAN_ISOLATED
    done
    echo BBHYPER_SHARED_TRUNK_RESTART_OK
fi

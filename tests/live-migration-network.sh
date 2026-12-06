#!/usr/bin/env bash
set -euo pipefail
umask 077
if [[ $# != 1 || ! -x $1 || $EUID != 0 ]]; then
    printf 'Run as root with the compute-engine test binary.\n' >&2
    exit 2
fi
binary=$(realpath -- "$1")
scratch=$(mktemp -d "${TMPDIR:-/tmp}/bbh-migration-net.XXXXXXXX")
suffix=${scratch##*.}
source="bbhm-net-${suffix}-source"
destination="bbhm-net-${suffix}-destination"
receiver=
cleanup() {
    if [[ -n "$receiver" ]]; then kill "$receiver" 2>/dev/null || true; wait "$receiver" 2>/dev/null || true; fi
    ip netns del "$destination" 2>/dev/null || true
    ip netns del "$source" 2>/dev/null || true
    rm -rf -- "$scratch"
}
trap cleanup EXIT
ip netns add "$source"
ip netns add "$destination"
ip -n "$source" link add bbh-mig type veth peer name bbh-mig netns "$destination"
for namespace in "$source" "$destination"; do
    ip -n "$namespace" link set bbh-mig up
    ip -n "$namespace" link add link bbh-mig name bbh-mig.72 type vlan id 72
    ip -n "$namespace" link set bbh-mig.72 mtu 1450 up
done
ip -n "$source" address add 198.18.96.1/30 dev bbh-mig.72
ip -n "$destination" address add 198.18.96.2/30 dev bbh-mig.72
ip -n "$source" -6 address add 2001:db8:96::1/64 dev bbh-mig.72 nodad
ip -n "$destination" -6 address add 2001:db8:96::2/64 dev bbh-mig.72 nodad
for ipv6 in 0 1; do
    export BBHYPER_TEST_MIGRATION_NETWORK_IPV6=$ipv6
    export BBHYPER_TEST_MIGRATION_NETWORK="$scratch/$ipv6"
    mkdir "$BBHYPER_TEST_MIGRATION_NETWORK"
    BBHYPER_TEST_MIGRATION_NETWORK_ROLE=destination ip netns exec "$destination" "$binary" \
        -test.v -test.run '^TestNativeLiveMigrationNetwork$' -test.timeout 15s &
    receiver=$!
    offer="$BBHYPER_TEST_MIGRATION_NETWORK/migration-network-offer.json"
    for _ in {1..100}; do
        if [[ -s "$offer" ]]; then break; fi
        if ! kill -0 "$receiver" 2>/dev/null; then wait "$receiver"; exit 1; fi
        sleep .02
    done
    test -s "$offer"
    BBHYPER_TEST_MIGRATION_NETWORK_ROLE=source ip netns exec "$source" "$binary" \
        -test.v -test.run '^TestNativeLiveMigrationNetwork$' -test.timeout 15s
    wait "$receiver"
    receiver=
    BBHYPER_TEST_MIGRATION_NETWORK_ROLE=closed ip netns exec "$source" "$binary" \
        -test.v -test.run '^TestNativeLiveMigrationNetwork$' -test.timeout 15s
done

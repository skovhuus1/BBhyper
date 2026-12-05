#!/bin/bash
set -euo pipefail
umask 077

receipt=$1
state=/var/lib/bbhyper/bbh-ci-quorum
cluster=112c743b-e54a-41f2-b745-04af9c105410
compute=/usr/lib/bbhyper/bbhyper-compute
controller=/var/lib/bbhyper/credentials/controller
agent=/etc/bbhyper-agent
node_id=$(< "$agent/agent-id")
agent_url=https://127.0.0.1:9450
client=https://127.0.0.1:2379
peer=https://127.0.0.1:2380
other1=https://127.0.0.1:2381
other2=https://127.0.0.1:2382
seeds="$node_id=$peer,ci-peer-one=$other1,ci-peer-two=$other2"
peers=()

cleanup() {
    local result=$?
    if (( result != 0 )); then
        journalctl -u bbh-quorum.service --boot -n 40 --no-pager >&2 || true
        for log in "$state"/ci-peer-*.log; do
            if [[ -f $log ]]; then tail -30 "$log" >&2; fi
        done
    fi
    for pid in "${peers[@]}"; do kill "$pid" 2>/dev/null || true; done
    wait || true
}
trap cleanup EXIT

agent_request() {
    curl --silent --show-error --max-time 12 --cacert "$agent/tls.crt" \
        --cert "$controller/tls.crt" --key "$controller/tls.key" \
        -H "Authorization: Bearer $(< "$agent/token")" -H "X-BBHyper-Agent-ID: $node_id" "$@"
}

for endpoint in "vms/$node_id" "container-jobs/$node_id" "native-backup-node/$node_id"; do
    test "$(agent_request -o /dev/null -w '%{http_code}' --request PUT --json '{}' "$agent_url/v1/$endpoint")" = 404
done
if "$compute" list || "$compute" check-backup-node; then exit 1; fi
test ! -e /var/lib/bbhyper/credentials/backup-node/tls.key
if systemctl is-active --quiet etcd.service || systemctl is-active --quiet bbh-backup-node.service; then exit 1; fi
test "$(systemctl is-enabled etcd.service || true)" = masked
first_boot=false
if [[ ! -s $receipt ]]; then
    first_boot=true
    test ! -e /etc/bbhyper/quorum/member.json
    if systemctl is-active --quiet bbh-quorum.service; then exit 1; fi
    grep -Fxq 'Quorum  pending' <<< "$(/usr/lib/bbhyper/bbhyper-console)"
    agent_request --fail "$agent_url/v1/quorum/$node_id" |
        python3 -c 'import json,sys; assert json.load(sys.stdin)["state"] == "unconfigured"'
    install -d -m 0700 "$state"
    openssl req -new -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -noenc -days 2 \
        -subj /CN=BBHyper-CI-Quorum -addext 'basicConstraints=critical,CA:TRUE' \
        -keyout "$state/ca.key" -out "$state/ca.pem" >/dev/null 2>&1
    openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -noenc -subj /CN=BBHyper-CI-member \
        -keyout "$state/member.key" -out "$state/node.csr" >/dev/null 2>&1
    openssl x509 -req -in "$state/node.csr" -CA "$state/ca.pem" -CAkey "$state/ca.key" -days 2 \
        -extfile <(printf '%s\n' 'subjectAltName=IP:127.0.0.1' 'extendedKeyUsage=serverAuth,clientAuth') \
        -out "$state/member.pem" >/dev/null 2>&1
    rm -- "$state/ca.key" "$state/node.csr"
fi

start_fixture_peer() {
    local name=$1 client_url=$2 peer_url=$3
    /usr/bin/etcd --name "$name" --data-dir "$state/$name" --listen-client-urls "$client_url" \
        --advertise-client-urls "$client_url" --listen-peer-urls "$peer_url" --initial-advertise-peer-urls "$peer_url" \
        --initial-cluster "$seeds" --initial-cluster-state new --initial-cluster-token "bbhyper-$cluster" \
        --client-cert-auth --trusted-ca-file "$state/ca.pem" --cert-file "$state/member.pem" --key-file "$state/member.key" \
        --peer-client-cert-auth --peer-trusted-ca-file "$state/ca.pem" --peer-cert-file "$state/member.pem" \
        --peer-key-file "$state/member.key" --tls-min-version TLS1.3 --log-level warn > "$state/$name.log" 2>&1 &
    peers+=("$!")
}

start_fixture_peer ci-peer-one https://127.0.0.1:2383 "$other1"
start_fixture_peer ci-peer-two https://127.0.0.1:2384 "$other2"

if [[ $first_boot == true ]]; then
    python3 - "$state" "$cluster" "$node_id" "$client" "$peer" "$other1" "$other2" <<'PYTHON' | "$compute" quorum-node configure
import base64
import json
from pathlib import Path
import sys

directory, cluster, node, client, peer, other1, other2 = sys.argv[1:]
material = {key: base64.b64encode((Path(directory) / file).read_bytes()).decode()
            for key, file in (("ca", "ca.pem"), ("certificate", "member.pem"), ("key", "member.key"))}
print(json.dumps({"clusterId": cluster, "nodeId": node, "state": "new", "bindAddress": "127.0.0.1",
                  "peerUrl": peer, "clientUrl": client, "peerTls": material, "clientTls": material,
                  "initialPeers": [{"name": name, "url": url} for name, url in
                                   ((node, peer), ("ci-peer-one", other1), ("ci-peer-two", other2))]}))
PYTHON
fi

quorum_request() {
    curl --silent --show-error --fail --max-time 4 --cacert "$state/ca.pem" \
        --cert "$state/member.pem" --key "$state/member.key" "$@"
}

wait_healthy() {
    for attempt in {1..35}; do
        if quorum_request "$client/health" 2>/dev/null | grep -Eq '"health"[[:space:]]*:[[:space:]]*"true"'; then return 0; fi
        sleep 1
    done
    return 1
}

wait_healthy
systemctl is-active --quiet bbh-quorum.service
grep -Fxq 'Quorum  active' <<< "$(/usr/lib/bbhyper/bbhyper-console)"
if curl --silent --fail --max-time 4 --cacert "$state/ca.pem" "$client/health"; then exit 1; fi
quorum_request --json '{}' "$client/v3/cluster/member/list" |
    python3 -c 'import json,sys; members=json.load(sys.stdin)["members"]; assert {m["name"] for m in members} == {sys.argv[1],"ci-peer-one","ci-peer-two"}; assert all(not m.get("isLearner") for m in members)' "$node_id"
member=$(quorum_request --json '{}' "$client/v3/maintenance/status" |
    python3 -c 'import json,sys; member=json.load(sys.stdin)["header"]["member_id"]; assert int(member); print(member)')

kill "${peers[0]}"
wait "${peers[0]}" || true
unset 'peers[0]'
wait_healthy
if [[ $first_boot == true ]]; then
    quorum_request --json '{"key":"Y2ktdm90ZQ==","value":"dmVyaWZpZWQ="}' "$client/v3/kv/put" >/dev/null
    echo "$member" > "$state/member-id"
    echo BBHYPER_QUORUM_ROLE_MAJORITY_OK
else
    test "$member" = "$(< "$state/member-id")"
    quorum_request --json '{"key":"Y2ktdm90ZQ=="}' "$client/v3/kv/range" |
        python3 -c 'import json,sys; assert json.load(sys.stdin)["kvs"][0]["value"] == "dmVyaWZpZWQ="'
    echo BBHYPER_QUORUM_ROLE_STORED_VOTE_OK
fi

#!/bin/bash
set -euo pipefail
umask 077

temp=$(mktemp -d)
trap 'rm -fr -- "$temp"' EXIT
expected=/usr/lib/bbhyper/bbh-ci-managed-join-sha
profile=/etc/bbhyper/management-join.json
listen=/etc/bbhyper-agent/managed
origin=https://127.0.0.1
controller=/var/lib/bbhyper/credentials/controller
hardware=$(tr '[:upper:]' '[:lower:]' < /sys/class/dmi/id/product_uuid)
version=$(/usr/lib/bbhyper/bbhyper-agent --version)
address=192.0.2.45
function request() {
    curl --silent --show-error --fail --max-time 22 --cacert /var/lib/bbhyper/credentials/tls.crt "$@"
}
function sql() { runuser -u postgres -- psql --no-password -X -qtA --set ON_ERROR_STOP=1 --dbname bbhyper "$@"; }

if [[ ${1:-} == --pxe ]]; then
    test -f /usr/lib/bbhyper/bbh-pxe-version
    test ! -e "$profile"
    test ! -e "$expected"
    # The proxy starts before database migrations and API initialization.
    deadline=$((SECONDS + 75))
    until curl --silent --fail --max-time 3 --cacert /var/lib/bbhyper/credentials/tls.crt \
        "$origin/health/ready" | grep -q '"status":"ready"'; do
        if (( SECONDS >= deadline )); then
            echo 'Management did not become ready after PXE installation.' >&2
            exit 1
        fi
        sleep 1
    done
else
    test "$(stat -c '%u:%a' "$profile")" = 0:600
    test "$(sha256sum "$profile" | cut -d ' ' -f 1)" = "$(< "$expected")"
    rm -- "$profile"
fi
systemctl is-enabled --quiet bbh-managed-join.timer
test ! -e "$listen"

org=$(< /proc/sys/kernel/random/uuid)
actor=$(< /proc/sys/kernel/random/uuid)
dc=$(< /proc/sys/kernel/random/uuid)
cluster=$(< /proc/sys/kernel/random/uuid)
launch=$(< /proc/sys/kernel/random/uuid)
read -r session digest < <(python3 -c 'import base64,hashlib,secrets; b=secrets.token_bytes(32); print(base64.urlsafe_b64encode(b).decode().rstrip("="),hashlib.sha256(b).hexdigest())')
sql <<SQL
INSERT INTO organizations (id,name) VALUES ('$org','Managed host fixture');
INSERT INTO users (id,organization_id,email,password_hash) VALUES ('$actor','$org','managed-join@example.test','fixture');
INSERT INTO role_assignments (user_id,role_id,scope_kind,scope_id) VALUES ('$actor','super-admin','organization','$org');
INSERT INTO sessions (token_digest,user_id,expires_at) VALUES (decode('$digest','hex'),'$actor',now()+interval '1 hour');
INSERT INTO datacenters (id,organization_id,name) VALUES ('$dc','$org','Fixture datacenter');
INSERT INTO host_clusters (id,organization_id,datacenter_id,name) VALUES ('$cluster','$org','$dc','Fixture cluster');
SQL
cookie="__Host-bbhyper-session=$session"
csrf=$(request -b "$cookie" "$origin/api/v1/session" | python3 -c 'import json,sys; print(json.load(sys.stdin)["csrfToken"])')
request -b "$cookie" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
    --data-binary "{\"name\":\"ISO-installed host\",\"address\":\"$address\",\"datacenterId\":\"$dc\",\"clusterId\":\"$cluster\",\"systemUuid\":\"$hardware\",\"version\":\"$version\",\"confirmed\":true}" \
    "$origin/api/v1/nodes/pxe/registrations/$launch/pairing-code" |
    python3 -c 'import json,sys; print(json.load(sys.stdin)["code"])' > "$temp/pairing-code"
ip address add "$address/32" scope host dev lo
if [[ ${1:-} == --pxe ]]; then
    /usr/lib/bbhyper/bbhyper-release fetch-management-join --code-file "$temp/pairing-code"
else
    # The disposable ISO fixture has two organizations on one machine. Exercise
    # the loopback agent operation directly. The UI rejects pairing with itself.
    local_agent=/etc/bbhyper-agent
    agent_id=$(< "$local_agent/agent-id")
    python3 -c 'import json,sys; code=sys.stdin.read().strip(); print(json.dumps(dict(code=code,origin=code.split("/#")[0],address=sys.argv[1],confirmed=True)))' "$address" \
        < "$temp/pairing-code" > "$temp/approval"
    curl --silent --show-error --fail --max-time 60 --cacert "$local_agent/tls.crt" \
        --cert "$controller/tls.crt" --key "$controller/tls.key" \
        -H "Authorization: Bearer $(< "$local_agent/token")" -H "X-BBHyper-Agent-ID: $agent_id" \
        -H 'Content-Type: application/json' -X PUT --data-binary "@$temp/approval" \
        "https://127.0.0.1:9450/v1/local-pairing/$agent_id" | grep -q '"state":"waiting"'
    rm -- "$temp/approval"
fi
for ((waited=0; waited<50; waited++)); do
    [[ -s $listen/enrolled.json && ! -e $profile ]] && break
    if systemctl is-failed --quiet bbh-managed-join.service; then
        systemctl reset-failed bbh-managed-join.service
        systemctl start --no-block bbh-managed-join.service
    fi
    sleep 1
done
if [[ ! -s $listen/enrolled.json || -e $profile ]]; then
    journalctl --no-pager -u bbh-managed-join.service -u bbh-agent.service -n 25 >&2
    exit 1
fi
host=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["hostId"])' "$listen/enrolled.json")
test "$(sql -c "SELECT h.cluster_id::text||':'||h.status FROM host_connections h JOIN managed_node_joins j ON j.host_id=h.id WHERE h.id='$host' AND j.grant_digest IS NULL AND j.delivery_payload IS NULL AND j.delivery_digest IS NULL")" = "$cluster:reachable"
if /usr/lib/bbhyper/bbhyper-release fetch-management-join --code-file "$temp/pairing-code"; then
    printf 'A consumed registration code still downloaded a profile.\n' >&2
    exit 1
fi
rm -- "$temp/pairing-code"
echo BBHYPER_INSTALLED_MANAGED_PAIRING_OK
test "$(stat -c '%u:%a' "$listen/token")" = 0:600
original=$(sha256sum "$listen/tls.crt" "$listen/token")
systemctl restart bbh-agent.service
for ((waited=0; waited<20; waited++)); do
    if curl --silent --fail --max-time 3 --cacert "$listen/tls.crt" --cert "$controller/tls.crt" --key "$controller/tls.key" \
        -H "Authorization: Bearer $(< "$listen/token")" "https://$address:9450/v1/inventory" > "$temp/inventory"; then break; fi
    sleep 1
done
python3 - "$temp/inventory" "$hardware" "$version" <<'PY'
import json
import sys

with open(sys.argv[1]) as source:
    info = json.load(source)
assert info["systemUuid"] == sys.argv[2] and info["version"] == sys.argv[3]
PY
test "$original" = "$(sha256sum "$listen/tls.crt" "$listen/token")"
ip address del "$address/32" dev lo
if [[ ${1:-} != --pxe ]]; then rm -- "$expected"; fi
echo BBHYPER_INSTALLED_MANAGED_JOIN_OK

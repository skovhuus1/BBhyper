#!/bin/bash
set -euo pipefail
umask 077

origin=$1
cookiejar=$2
csrf=$3
host=$4
tool=/usr/lib/bbhyper/bbhyper-release
credentials=/var/lib/bbhyper/credentials
work=$(mktemp -d)
trust=/etc/bbhyper/update-keys/bbh-ci-boot-test.pem
finish() {
    local status=$?
    if ((status != 0)); then
        journalctl -b -u bbh-agent -n 25 --no-pager || true
    fi
    rm -f -- "$trust"
    rm -rf -- "$work"
}
trap finish EXIT

# Test the minimal installed appliance configuration where the incident occurred.
test ! -S /run/dbus/system_bus_socket
local_version=$(< /etc/bbhyper/version)
local_version=${local_version#BBHyper }
core=${local_version%%[-+]*}
IFS=. read -r major minor patch <<< "$core"
version="$major.$minor.$((patch + 1))"
channel=stable
if [[ $local_version == *-dev.* ]]; then
    version+=-dev.0
    channel=development
fi
install -m 0600 /usr/lib/bbhyper/bbh-ci-boot-package.tar.zst "$work/bbhyper-update-amd64.tar.zst"
printf 'Metadata fixture\n' > "$work/BBHyper-amd64.iso"
printf '{}\n' > "$work/SBOM.json"
"$tool" manifest --directory "$work" --version "$version" --channel "$channel" \
    --commit 0000000000000000000000000000000000000000 > "$work/release-manifest.json"
openssl genpkey -algorithm ED25519 -out "$work/signing.pem"
if [[ ! -d ${trust%/*} ]]; then install -d -m 0755 "${trust%/*}"; fi
openssl pkey -in "$work/signing.pem" -pubout -out "$trust"
"$tool" sign --manifest "$work/release-manifest.json" --private-key "$work/signing.pem" > "$work/release-manifest.sig"
plan_args=(--system-root / --directory "$work" --public-key "$trust" --channel "$channel")
"$tool" plan-node "${plan_args[@]}" > "$work/plan"
plan=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["planId"])' < "$work/plan")
manifest=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])' < "$work/plan")
"$tool" prepare-node "${plan_args[@]}" --expect-plan "$plan" > "$work/prepared"
preview=$(python3 - "$work/plan" <<'PYTHON'
import collections
import json
import sys

with open(sys.argv[1]) as source:
    plan = json.load(source)
actions = collections.Counter(entry["action"] for entry in plan["files"])
assert actions["review-config"] == 0
print(json.dumps({
    "manifestId": plan["id"], "planId": plan["planId"],
    "channel": plan["manifest"]["channel"], "installedVersion": plan["installedVersion"],
    "version": plan["manifest"]["version"], "add": actions["add"],
    "replace": actions["replace"], "keep": actions["keep"], "reviewConfig": [],
    "prepared": True, "reused": False,
}))
PYTHON
)

# Seed the completed approval from the actual signed plan. Downloads through
# GitHub are exercised separately because this installed VM has no network.
preparation=$(< /proc/sys/kernel/random/uuid)
runuser -u postgres -- psql --no-password --set=ON_ERROR_STOP=1 --dbname=bbhyper \
    --set=host="$host" --set=id="$preparation" --set=manifest="$manifest" \
    --set=plan="$plan" --set=channel="$channel" --set=preview="$preview" <<'SQL'
INSERT INTO jobs (id, organization_id, actor_id, host_id, kind, request, result, status, finished_at)
SELECT :'id', host.organization_id, actor.id, host.id, 'update.prepare',
    jsonb_build_object('channel',:'channel'::text,'manifestId',:'manifest'::text,'sourceJobId',gen_random_uuid(),'expectedPlan',:'plan'::text),
    :'preview'::jsonb,
    'completed', now()
FROM host_connections host JOIN users actor ON actor.organization_id=host.organization_id
WHERE host.id=:'host' AND actor.username='bbhyper-ci';
SQL

request() {
    curl --silent --show-error --fail --max-time 15 --cacert "$credentials/tls.crt" -b "$cookiejar" \
        -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' "$@"
}

observe() {
    request -X POST "$origin/api/v1/hosts/$host/refresh"
    request "$origin/api/v1/updates" | python3 -c \
        'import json,sys; records=json.load(sys.stdin)["bootHosts"]; print(next(item["boot"]["revision"] for item in records if item["hostId"] == sys.argv[1]))' "$host"
}

expect_job() {
    local id=$1 expected=$2 waited
    for ((waited=0; waited<50; waited++)); do
        request "$origin/api/v1/jobs/$id" > "$work/job"
        if grep -Fq '"status":"completed"' "$work/job"; then
            grep -Fq "\"state\":\"$expected\"" "$work/job"
            grep -Fq "\"operationId\":\"$id\"" "$work/job"
            return
        fi
        if grep -Eq '"status":"(failed|recovery_required)"' "$work/job"; then break; fi
        sleep 1
    done
    cat "$work/job" >&2
    return 1
}

revision=$(observe)
schedule=$(< /proc/sys/kernel/random/uuid)
request --data-binary "$(printf '{"jobId":"%s","revision":"%s","replaceConfig":false}' "$schedule" "$revision")" \
    "$origin/api/v1/updates/preparations/$preparation/schedule" > "$work/schedule"
expect_job "$schedule" scheduled
test "$(readlink /system-update)" = /var/lib/bbhyper/update-transactions
revision=$(observe)
cancel=$(< /proc/sys/kernel/random/uuid)
request --data-binary "$(printf '{"jobId":"%s","planId":"%s","revision":"%s"}' "$cancel" "$plan" "$revision")" \
    "$origin/api/v1/updates/hosts/$host/cancel-scheduled" > "$work/cancel"
expect_job "$cancel" canceled
test ! -e /system-update && test ! -L /system-update
test "$(cat /etc/bbhyper/version)" = "BBHyper $local_version"
echo BBHYPER_BOOT_UPDATE_WITHOUT_DBUS_OK

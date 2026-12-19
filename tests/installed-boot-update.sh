#!/bin/bash
set -euo pipefail
umask 077

menu_probe=/var/lib/bbhyper/bbh-ci-boot-menu
if [[ ${1:-} == --check-boot-menu ]]; then
    expected=$(< "$menu_probe/version")
    test -L /system-update
    test "$(< /etc/bbhyper/version)" = "BBHyper $expected"
    grep -Eq '^set theme=.*/usr/share/bbhyper/boot/host-menu\.txt$' /boot/grub/grub.cfg
    grep -Fxq "    text = \"$expected\"" /usr/share/bbhyper/boot/host-menu.txt
    printf '%s\n' "$expected" > "$menu_probe/before-restart"
    exit 0
fi

origin=$1
cookiejar=$2
csrf=$3
host=$4
mode=${5:-cancel}
tool=/usr/lib/bbhyper/bbhyper-release
credentials=/var/lib/bbhyper/credentials
work=$(mktemp -d)
trust=/etc/bbhyper/update-keys/bbh-ci-boot-test.pem
keep_trust=false
finish() {
    local status=$?
    if ((status != 0)); then
        journalctl -b -u bbh-agent -n 25 --no-pager || true
    fi
    if [[ $keep_trust == false ]]; then rm -f -- "$trust"; fi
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
if [[ $local_version == *-beta.* ]]; then
    version+=-beta.0
    channel=beta
elif [[ $local_version == *-dev.* ]]; then
    version+=-dev.0
    channel=development
fi
install -m 0600 /usr/lib/bbhyper/bbh-ci-boot-package.tar.zst "$work/bbhyper-update-amd64.tar.zst"
printf 'Metadata fixture\n' > "$work/BBHyper-amd64.iso"
printf '{}\n' > "$work/SBOM.json"
fixture_commit=0000000000000000000000000000000000000000
if [[ $mode == apply ]]; then fixture_commit=1111111111111111111111111111111111111111; fi
"$tool" manifest --directory "$work" --version "$version" --channel "$channel" \
    --commit "$fixture_commit" > "$work/release-manifest.json"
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
if [[ $mode == apply ]]; then
    install -d -m 0700 "$menu_probe"
    "$tool" stage --directory "$work" --cache /var/lib/bbhyper/node-updates --public-key "$trust" \
        --channel "$channel" --installed-version "$local_version" > "$work/downloaded"
    printf '%s\n' "$manifest" > "$menu_probe/manifest"
    sha256sum "$credentials/tls.crt" "$credentials/tls.key" \
        "$credentials/controller/tls.crt" "$credentials/controller/tls.key" \
        /etc/bbhyper-agent/tls.crt /etc/bbhyper-agent/tls.key > "$menu_probe/tls-before"
    # Recreate the boot-image configuration on an older installed host.
    cat > /etc/default/grub.d/60-bbhyper.cfg <<'LEGACY'
GRUB_DISTRIBUTOR=BBHyper
GRUB_BACKGROUND=/usr/share/bbhyper/boot/uefi.png
GRUB_CMDLINE_LINUX_DEFAULT="${GRUB_CMDLINE_LINUX_DEFAULT:-quiet} splash"
LEGACY
    grub-mkconfig -o /boot/grub/grub.cfg
    if grep -Fq 'host-menu.txt' /boot/grub/grub.cfg; then
        echo 'The test failed to restore the older GRUB policy.' >&2
        exit 1
    fi
    install -d -m 0700 "$menu_probe"
    printf '%s\n' "$version" > "$menu_probe/version"
    printf '%s\n' "$plan" > "$menu_probe/plan"
    dropin=/etc/systemd/system/bbh-system-update.service.d
    install -d -m 0755 "$dropin"
    cat > "$dropin/99-bbh-ci-verify-menu.conf" <<'UNIT'
[Service]
ExecStartPost=/usr/lib/bbhyper/bbh-ci-boot-update --check-boot-menu
UNIT
    # Recreate an installed version from before the additional gateway files.
    systemctl disable --now bbh-management-gateway.timer bbh-management-gateway.socket
    for path in /usr/lib/bbhyper/bbhyper-management-gateway \
        /etc/systemd/system/bbh-management-gateway.{service,timer,socket} \
        /etc/systemd/system/bbh-management-gateway@.service; do
        mv -- "$path" "$work/"
        test ! -e "$path"
    done
    echo BBHYPER_INSTALLED_GATEWAY_LEGACY_LAYOUT
    keep_trust=true
    exit 0
fi
revision=$(observe)
cancel=$(< /proc/sys/kernel/random/uuid)
request --data-binary "$(printf '{"jobId":"%s","planId":"%s","revision":"%s"}' "$cancel" "$plan" "$revision")" \
    "$origin/api/v1/updates/hosts/$host/cancel-scheduled" > "$work/cancel"
expect_job "$cancel" canceled
test ! -e /system-update && test ! -L /system-update
test "$(cat /etc/bbhyper/version)" = "BBHyper $local_version"
echo BBHYPER_BOOT_UPDATE_WITHOUT_DBUS_OK

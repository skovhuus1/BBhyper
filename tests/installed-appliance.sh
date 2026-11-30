#!/bin/bash
set -euo pipefail
umask 077

temp=$(mktemp -d)
trap 'rm -fr -- "$temp"' EXIT
credentials=/var/lib/bbhyper/credentials
origin=https://127.0.0.1
cookiejar="$temp/session"

request() {
    curl --silent --show-error --fail --max-time 15 --cacert "$credentials/tls.crt" "$@"
}

for ((waited=0; waited<60; waited++)); do
    if request "$origin/health/ready" > "$temp/ready" 2>/dev/null; then
        break
    fi
    sleep 1
done
grep -q '"status":"ready"' "$temp/ready"
test "$(< /etc/bbhyper/version)" = "BBHyper $(/usr/lib/bbhyper/bbhyper-agent --version)"
request "$origin/" | grep -q '<title>BBhyper</title>'
test "$(request "$origin/api/v1/session" | grep -c '"setupRequired":true')" = 1

password=$(openssl rand -base64 32)
bootstrap=$(<"$credentials/bootstrap-token")
printf '{"email":"ci@example.test","password":"%s","bootstrapToken":"%s"}' "$password" "$bootstrap" > "$temp/setup"
unset password bootstrap
request -c "$cookiejar" -H "Origin: $origin" -H 'Content-Type: application/json' --data-binary "@$temp/setup" "$origin/api/v1/setup"
rm -- "$temp/setup"
request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/inventory"
grep -q '"endpoint":"https://127.0.0.1:9450"' "$temp/inventory"
grep -q '"kind":"host"' "$temp/inventory"

host=$(sed -n 's/^{"hosts":\[{"id":"\([0-9a-f-]*\)".*/\1/p' "$temp/inventory")
test "${#host}" -eq 36
csrf=$(request -b "$cookiejar" "$origin/api/v1/session" | sed -n 's/.*"csrfToken":"\([A-Za-z0-9_-]*\)".*/\1/p')
test -n "$csrf"
vm=1710f370-d185-4d7e-84db-ec4565b14c62
start=false
expected=stopped
if [[ -c /dev/kvm ]]; then
    start=true
    expected=running
fi
printf '{"id":"%s","name":"CI VM","vcpus":1,"memoryMiB":128,"diskGiB":1,"start":%s}' "$vm" "$start" > "$temp/vm"
create() {
    request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
        --data-binary "@$temp/vm" "$origin/api/v1/hosts/$host/vms"
}
create > "$temp/accepted"
grep -q "\"id\":\"$vm\"" "$temp/accepted"
create > "$temp/replay"
grep -q "\"id\":\"$vm\"" "$temp/replay"
for ((waited=0; waited<50; waited++)); do
    request -b "$cookiejar" "$origin/api/v1/jobs/$vm" > "$temp/job"
    if grep -q '"status":"completed"' "$temp/job"; then
        break
    fi
    if grep -Eq '"status":"(failed|recovery_required)"' "$temp/job"; then
        cat "$temp/job" >&2
        exit 1
    fi
    sleep 1
done
grep -q "\"result\":{\"id\":\"$vm\",\"state\":\"$expected\"}" "$temp/job"
request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/with-vm"
grep -q "\"externalId\":\"$vm\"" "$temp/with-vm"
test -f "/etc/bbhyper/vms/$vm.json"

systemctl restart bbh-manager.service
for ((waited=0; waited<30; waited++)); do
    if request "$origin/health/ready" >/dev/null 2>&1; then
        break
    fi
    sleep 1
done
request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/restarted"
grep -q '"endpoint":"https://127.0.0.1:9450"' "$temp/restarted"
request -b "$cookiejar" "$origin/api/v1/jobs/$vm" > "$temp/recovered"
grep -q "\"result\":{\"id\":\"$vm\",\"state\":\"$expected\"}" "$temp/recovered"
grep -q '"events":\[{"status":"queued"' "$temp/recovered"
if [[ $start == true ]]; then
    /usr/lib/bbhyper/bbhyper-compute status "$vm" | grep -q '"running":true'
fi
printf '\nBBHYPER_VM_JOB_OK state=%s\n' "$expected"
printf '\nBBHYPER_INSTALLED_SMOKE_OK\n'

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
systemctl restart bbh-manager.service
for ((waited=0; waited<30; waited++)); do
    if request "$origin/health/ready" >/dev/null 2>&1; then
        break
    fi
    sleep 1
done
request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/restarted"
grep -q '"endpoint":"https://127.0.0.1:9450"' "$temp/restarted"
printf '\nBBHYPER_INSTALLED_SMOKE_OK\n'

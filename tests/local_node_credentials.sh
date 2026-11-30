#!/bin/bash
set -euo pipefail
umask 077

agent=.bbhyper/smoke-agent
install -d -m 0700 "$agent"
install -d -m 0755 "$agent/iso"
cat /proc/sys/kernel/random/uuid > "$agent/agent-id"
openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n' > "$agent/token"
openssl req -new -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 \
    -nodes -days 1 -subj '/CN=127.0.0.1' -addext 'subjectAltName=IP:127.0.0.1' \
    -addext 'extendedKeyUsage=serverAuth' -out "$agent/tls.crt" -keyout "$agent/tls.key" >/dev/null 2>&1
openssl req -new -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 \
    -nodes -days 1 -subj '/CN=BBHyper CI Controller' -addext 'extendedKeyUsage=clientAuth' \
    -out "$agent/controller-ca.crt" -keyout .bbhyper/smoke-client.key >/dev/null 2>&1
chmod 0444 "$agent"/{agent-id,token,tls.crt,tls.key,controller-ca.crt} .bbhyper/smoke-client.key

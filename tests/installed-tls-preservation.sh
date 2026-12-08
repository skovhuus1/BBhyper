#!/bin/bash
set -euo pipefail
umask 077

source <(sed -n '/^is_backup_loopback_certificate() {/,/^}$/p; /^ensure_tls() (/,/^)$/p' "$1")
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
openssl req -new -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
    -days 1 -subj '/CN=hypervisor.example.test' -addext 'subjectAltName=DNS:hypervisor.example.test' \
    -keyout "$work/tls.key" -out "$work/tls.crt" >/dev/null 2>&1
sha256sum "$work/tls.key" "$work/tls.crt" > "$work/identity"
ensure_tls "$work" 192.0.2.25 serverAuth
ensure_tls "$work" 192.0.2.26 serverAuth true
sha256sum --status -c "$work/identity"

sha256sum "$work/tls.key" > "$work/key"
mv -- "$work/tls.crt" "$work/original.crt"
ensure_tls "$work" 192.0.2.26 serverAuth
sha256sum --status -c "$work/key"
openssl x509 -in "$work/tls.crt" -noout -checkip 192.0.2.26

openssl genpkey -algorithm ED25519 -out "$work/alternate.key"
mv -- "$work/alternate.key" "$work/tls.key"
sha256sum "$work/tls.key" "$work/tls.crt" > "$work/mismatch"
if ensure_tls "$work" 192.0.2.26 serverAuth; then
    echo 'The initializer accepted an unrelated private key.' >&2
    exit 1
fi
sha256sum --status -c "$work/mismatch"

backup="$work/backup"
install -d -m 0700 "$backup"
ensure_tls "$backup" 127.0.0.1 serverAuth true
sha256sum "$backup/tls.key" > "$work/backup-key"
is_backup_loopback_certificate "$backup/tls.crt"
sha256sum "$backup/tls.crt" > "$work/loopback-certificate"
ensure_tls "$backup" 127.0.0.1 serverAuth true
sha256sum --status -c "$work/loopback-certificate"
ensure_tls "$backup" 192.0.2.27 serverAuth true
sha256sum --status -c "$work/backup-key"
openssl x509 -in "$backup/tls.crt" -noout -checkip 192.0.2.27
sha256sum "$backup/tls.crt" > "$work/backup-certificate"
ensure_tls "$backup" 192.0.2.27 serverAuth true
sha256sum --status -c "$work/backup-certificate"
echo BBHYPER_TLS_IDENTITY_PRESERVED

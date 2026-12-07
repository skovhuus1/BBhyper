#!/bin/bash
set -euo pipefail
umask 077

test "$#" = 3
test "$EUID" = 0
test_binary=$(realpath -- "$1")
compute=$(realpath -- "$2")
minio=$(realpath -- "$3")
test -x "$test_binary" && test -x "$compute" && test -x "$minio"
printf '%s  %s\n' 7c5bd8512c6e966455b1d198209358b2d191c77a83ab377c4073281065fb855f "$minio" | sha256sum --check
timer=$(realpath -- "$(dirname -- "$0")/platform-metadata-systemd.sh")

work=$(mktemp -d)
server=
cleanup() {
    local status=$?
    if [[ -n $server ]]; then
        kill "$server" 2>/dev/null || true
        wait "$server" 2>/dev/null || true
    fi
    if (( status != 0 )); then tail -40 "$work/minio.log" >&2 || true; fi
    rm -rf -- "$work"
}
trap cleanup EXIT
mkdir "$work/certs" "$work/data"
openssl req -x509 -nodes -days 1 -newkey rsa:2048 -subj '/CN=127.0.0.1' \
    -addext 'subjectAltName=IP:127.0.0.1' -addext 'basicConstraints=critical,CA:TRUE' \
    -keyout "$work/certs/private.key" -out "$work/certs/public.crt" >/dev/null 2>&1
port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
password="fixture$(openssl rand -hex 18)"
MINIO_ROOT_USER=fixture-access MINIO_ROOT_PASSWORD="$password" MINIO_BROWSER=off \
    "$minio" server "$work/data" --address "127.0.0.1:$port" --console-address 127.0.0.1:0 \
    --certs-dir "$work/certs" > "$work/minio.log" 2>&1 &
server=$!
endpoint="https://127.0.0.1:$port"
for ((attempt=0; attempt<60; attempt++)); do
    if curl --silent --fail --max-time 2 --noproxy '*' --cacert "$work/certs/public.crt" \
        "$endpoint/minio/health/ready" >/dev/null; then break; fi
    kill -0 "$server"
    sleep 0.25
done
curl --silent --fail --max-time 2 --noproxy '*' --cacert "$work/certs/public.crt" "$endpoint/minio/health/ready" >/dev/null
BBHYPER_TEST_S3_ENDPOINT="$endpoint" BBHYPER_TEST_S3_CA="$work/certs/public.crt" \
    BBHYPER_TEST_S3_ACCESS_KEY=fixture-access BBHYPER_TEST_S3_SECRET_KEY="$password" \
    BBHYPER_TEST_METADATA_COMPUTE="$compute" BBHYPER_TEST_METADATA_TIMER="$timer" \
    "$test_binary" -test.v -test.run '^TestNativePlatformMetadataS3$' -test.timeout 3m | tee "$work/probe.log"
grep -Fq BBHYPER_METADATA_S3_RECOVERY_OK "$work/probe.log"
grep -Fq BBHYPER_METADATA_S3_OBJECT_LOCK_OK "$work/probe.log"
grep -Fq BBHYPER_METADATA_TIMER_S3_OK "$work/probe.log"

#!/bin/bash
set -euo pipefail

if (( EUID != 0 )); then
    echo 'Run the isolated S3 test as root to create private fixtures and clean up container-owned files.' >&2
    exit 2
fi

test_bin=$(realpath -- "$1")
compute=$(realpath -- "$2")
minio=$(realpath -- "$3")
test -x "$test_bin" && test -x "$compute" && test -x "$minio"
printf '%s  %s\n' 7c5bd8512c6e966455b1d198209358b2d191c77a83ab377c4073281065fb855f "$minio" | sha256sum --check

work=$(mktemp -d)
network="bbh-offsite-${work##*.}"
server="$network-s3"
cleanup() {
    docker rm -f "$server" >/dev/null 2>&1 || true
    docker network rm "$network" >/dev/null 2>&1 || true
    rm -rf -- "$work"
}
trap cleanup EXIT
install -d -m 0700 "$work/certs" "$work/remote" "$work/offline" "$work/transfer"
offline_recipient=$(docker run --rm --network none \
    -v "$compute:/compute:ro" -v "$work/offline:/offline" debian:13-slim \
    /compute backup offsite-keygen --file /offline/recovery.age-key)

openssl req -x509 -nodes -days 1 -newkey rsa:2048 -subj '/CN=backup-site' \
    -addext 'subjectAltName=DNS:backup-site' -addext 'basicConstraints=critical,CA:TRUE' \
    -keyout "$work/certs/private.key" -out "$work/certs/public.crt" >/dev/null 2>&1
chmod 0600 "$work/certs/public.crt"
login_password="fixture$(openssl rand -hex 16)"
docker network create --internal "$network" >/dev/null
docker run --rm -d --name "$server" --network "$network" --network-alias backup-site \
    -v "$minio:/minio:ro" -v "$work/remote:/data" -v "$work/certs:/certs:ro" \
    -e MINIO_ROOT_USER=fixture-access -e "MINIO_ROOT_PASSWORD=$login_password" -e MINIO_BROWSER=off \
    --entrypoint /minio debian:13-slim server /data --address :9000 --console-address 127.0.0.1:9001 --certs-dir /certs >/dev/null
for attempt in {1..30}; do
    if docker exec "$server" bash -c 'true >/dev/tcp/127.0.0.1/9000' >/dev/null 2>&1; then break; fi
    if (( attempt == 30 )); then
        docker logs "$server" >&2
        exit 1
    fi
    sleep 1
done

docker run --rm --network "$network" \
    -v "$test_bin:/backup.test:ro" -v "$work/certs/public.crt:/ca.crt:ro" -v "$work/transfer:/transfer" \
    -e BBHYPER_TEST_S3_ENDPOINT=https://backup-site:9000 -e BBHYPER_TEST_S3_CA=/ca.crt \
    -e BBHYPER_TEST_S3_ACCESS_KEY=fixture-access -e "BBHYPER_TEST_S3_SECRET_KEY=$login_password" \
    -e BBHYPER_TEST_S3_EXPORT_DIR=/transfer -e "BBHYPER_TEST_S3_OFFLINE_RECIPIENT=$offline_recipient" \
    debian:13-slim /backup.test -test.v -test.run '^TestNativeS3SiteExport$' -test.timeout 1m | tee "$work/export.log"
grep -Fq 'BBHYPER_NATIVE_S3_REMOTE_TLS_EXPORT_OK' "$work/export.log"
docker stop "$server" >/dev/null

docker run --rm --network none -v "$compute:/compute:ro" -v "$work/offline:/offline:ro" \
    -v "$work/transfer:/transfer:ro" debian:13-slim bash -euc '
    read -r point manifest disk < /transfer/expected
    install -d -m 0700 /recovery
    /compute backup init --repository /recovery
    /compute backup offsite-import --repository /recovery --archive "/transfer/$point.bbh.age" \
      --identity /offline/recovery.age-key --id "$point" --expect-manifest "$manifest"
    /compute backup verify --repository /recovery --id "$point" --expect-manifest "$manifest"
    printf "%s  %s\n" "$disk" "/recovery/$point/disk.qcow2" | sha256sum --check
'
echo BBHYPER_NATIVE_OFFLINE_SITE_RESTORE_OK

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
    set -o pipefail
    read -r point manifest disk < /transfer/expected
    install -d -m 0700 /recovery
    /compute backup init --repository /recovery
    /compute backup offsite-import --repository /recovery --archive "/transfer/$point.bbh.age" \
      --identity /offline/recovery.age-key --id "$point" --expect-manifest "$manifest"
    /compute backup verify --repository /recovery --id "$point" --expect-manifest "$manifest"
    printf "%s  %s\n" "$disk" "/recovery/$point/disk.qcow2" | sha256sum --check

    # A virtual sequential volume managed by GNU dd. The relay preserves
    # exact byte counts, including the final short block.
    opts=(--identity /offline/recovery.age-key --id "$point" --expect-manifest "$manifest")
    /compute backup stream-export --repository /recovery "${opts[@]}" |
        dd of=/volume.bbh bs=64K iflag=fullblock conv=fsync status=none
    test -s /volume.bbh
    mv /recovery /detached
    head -c -1 /volume.bbh > /truncated.bbh
    if /compute backup stream-verify "${opts[@]}" < /truncated.bbh; then exit 1; fi
    dd if=/volume.bbh bs=32K status=none | /compute backup stream-verify "${opts[@]}"
    install -d -m 0700 /restored
    /compute backup init --repository /restored
    if /compute backup stream-import --repository /restored "${opts[@]}" < /truncated.bbh; then exit 1; fi
    test ! -e "/restored/$point"
    for pass in 1 2; do
        dd if=/volume.bbh bs=32K status=none |
            /compute backup stream-import --repository /restored "${opts[@]}"
    done
    /compute backup verify --repository /restored --id "$point" --expect-manifest "$manifest"
    printf "%s  %s\n" "$disk" "/restored/$point/disk.qcow2" | sha256sum --check
    echo BBHYPER_NATIVE_SEQUENTIAL_VOLUME_RESTORE_OK
'
echo BBHYPER_NATIVE_OFFLINE_SITE_RESTORE_OK

# Exercise the packaged command with two independent virtual media, no network,
# and the actual encrypted export from the previous site.
docker run --rm --network none --tmpfs /a:size=32m --tmpfs /b:size=32m --tmpfs /drive:size=64m \
    -v "$compute:/usr/lib/bbhyper/bbhyper-compute:ro" \
    -v "$work/offline:/offline:ro" -v "$work/transfer:/transfer:ro" \
    python:3.13-slim-trixie bash -euc '
    test -x /usr/bin/python3 || ln -s /usr/local/bin/python3 /usr/bin/python3
    cli=/usr/lib/bbhyper/bbhyper-compute
    read -r point manifest disk < /transfer/expected
    install -d -m 0700 /source /restore /etc/bbhyper/data
    "$cli" backup init --repository /source
    "$cli" backup init --repository /restore
    "$cli" backup offsite-import --repository /source --archive "/transfer/$point.bbh.age" \
        --identity /offline/recovery.age-key --id "$point" --expect-manifest "$manifest"
    echo a >/a/.bbhyper-label
    echo b >/b/.bbhyper-label
    umask 077
    cat >/etc/bbhyper/data/lab.json <<EOF
{"name":"lab","identity":"/offline/recovery.age-key","repository":"/source","restore":"/restore",
 "volumes":{"a":"/a","b":"/b"},"volume_bytes":12582912,
 "limits":{"jobs":2,"bytes":67108864,"ops":1000,"job_bytes":33554432,"job_ops":500}}
EOF
    data(){ "$cli" data "$1" lab "$point" "$manifest"; }
    data archive
    echo single >/drive/.bbhyper-label
    cat >/etc/bbhyper/data/drive.json <<EOF
{"name":"drive","identity":"/offline/recovery.age-key","repository":"/source","restore":"/drive-restore",
 "drive":"/drive","labels":["single"],"catalog_label":"single","wait_seconds":0,"volume_bytes":52428800,
 "limits":{"jobs":1,"bytes":67108864,"ops":1000,"job_bytes":33554432,"job_ops":500}}
EOF
    drive(){ "$cli" data "$1" drive "$point" "$manifest"; }
    drive archive
    mv /var/lib/bbhyper/data-services/catalog/drive /detached-catalog
    test -s /a/*.bbh && test -s /b/*.bbh || exit 1
    mv /source /detached
    echo wrong >/drive/.bbhyper-label
    if drive recover-catalog; then exit 1; fi
    echo single >/drive/.bbhyper-label
    drive recover-catalog
    cmp "/detached-catalog/$point.json" "/var/lib/bbhyper/data-services/catalog/drive/$point.json"
    install -d -m 0700 /drive-restore
    "$cli" backup init --repository /drive-restore
    drive restore
    printf "%s  %s\n" "$disk" "/drive-restore/$point/disk.qcow2" | sha256sum --check
    echo BBHYPER_MEDIA_CATALOG_REBUILT_OK
    data verify
    echo wrong >/b/.bbhyper-label
    if data restore; then exit 1; fi
    echo b >/b/.bbhyper-label
    mv /b/*.bbh /saved
    file=$(basename /a/*.bbh)
    cp /saved "/b/$file"
    printf x >>"/b/$file"
    if data restore; then exit 1; fi
    test ! -e "/restore/$point"
    cp /saved "/b/$file"
    data restore
    "$cli" backup verify --repository /restore --id "$point" --expect-manifest "$manifest"
    printf "%s  %s\n" "$disk" "/restore/$point/disk.qcow2" | sha256sum --check
    echo BBHYPER_ROTATING_MEDIA_RESTORE_OK
'

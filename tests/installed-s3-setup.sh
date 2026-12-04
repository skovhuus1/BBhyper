#!/usr/bin/env bash
set -euo pipefail
umask 077

origin=$1
session=$2
csrf=$3
host=$4
work=$(mktemp -d)
minio_pid=
cleanup() {
    local status=$?
    if [[ -n "$minio_pid" ]]; then
        kill "$minio_pid" 2>/dev/null || true
        wait "$minio_pid" 2>/dev/null || true
    fi
    if (( status != 0 )); then
        systemctl --no-pager --plain --failed || true
        journalctl --no-pager -u bbh-agent -n 25 || true
    fi
    rm -rf -- "$work"
}
trap cleanup EXIT

mkdir "$work/certs" "$work/data"
openssl req -x509 -nodes -days 1 -newkey rsa:2048 -subj '/CN=localhost' \
    -addext 'subjectAltName=IP:127.0.0.1' -addext 'basicConstraints=critical,CA:TRUE' \
    -keyout "$work/certs/private.key" -out "$work/certs/public.crt" >/dev/null 2>&1
export MINIO_ROOT_USER=fixture-s3-access MINIO_ROOT_PASSWORD=fixture-s3-password MINIO_BROWSER=off
s3_url=https://127.0.0.1:19000
/usr/lib/bbhyper/bbh-ci-s3-minio server "$work/data" --address 127.0.0.1:19000 \
    --console-address 127.0.0.1:19001 --certs-dir "$work/certs" > "$work/minio.log" 2>&1 &
minio_pid=$!
for attempt in $(seq 1 30); do
    if curl --fail --silent --max-time 2 --cacert "$work/certs/public.crt" "$s3_url/minio/health/ready" >/dev/null; then
        break
    fi
    if (( attempt == 30 )); then
        echo 'The isolated S3 server did not start.' >&2
        exit 1
    fi
    sleep 1
done
empty_sha=$(printf '' | sha256sum | cut -d ' ' -f 1)
curl --silent --show-error --fail --max-time 15 --cacert "$work/certs/public.crt" \
    --aws-sigv4 'aws:amz:us-east-1:s3' --user "$MINIO_ROOT_USER:$MINIO_ROOT_PASSWORD" \
    -H "x-amz-content-sha256: $empty_sha" -X PUT "$s3_url/bbh-appliance-wizard" >/dev/null
/usr/lib/bbhyper/bbhyper-compute backup offsite-keygen --file "$work/identity" >/dev/null
repository=$(cat /proc/sys/kernel/random/uuid)
python3 - "$work" "$repository" "$s3_url" <<'PYTHON'
import json
import os
import sys
from pathlib import Path

work = Path(sys.argv[1])
repository, endpoint = sys.argv[2:]
connection = {'repositoryId': repository, 'bucket': 'bbh-appliance-wizard', 'endpoint': endpoint,
              'region': 'us-east-1', 'prefix': 'wizard/' + repository,
              'certificateAuthority': (work / 'certs/public.crt').read_text(),
              'accessKey': os.environ['MINIO_ROOT_USER'], 'secretKey': os.environ['MINIO_ROOT_PASSWORD']}
(work / 'test').write_text(json.dumps(connection))
(work / 'invalid').write_text(json.dumps(dict(connection, secretKey='wrong-test-credential')))
registration = dict(connection, name='BBHyper appliance S3', recoveryIdentity=(work / 'identity').read_text().strip())
(work / 'register').write_text(json.dumps(registration))
PYTHON

request() {
    curl --silent --show-error --fail --max-time 30 --cacert /var/lib/bbhyper/credentials/tls.crt -b "$session" "$@"
}
post() {
    local input=$1 url=$2
    shift 2
    request -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
        --data-binary "@$input" "$@" "$url"
}
base="$origin/api/v1/hosts/$host/backup-repositories"
registry=/etc/bbhyper/backup-repositories
test "$(stat -c '%u:%g %a' "$registry")" = '0:0 700'
test "$(post "$work/invalid" "$base/s3/test" --no-fail -o "$work/rejected" -w '%{http_code}')" = 409
grep -q '"code":"backup_s3_connection_failed"' "$work/rejected"
post "$work/test" "$base/s3/test" > "$work/tested"
test ! -e "$registry/$repository.s3.json"
test ! -e "$registry/.$repository.s3-key"
test "$(request --no-fail -o "$work/csrf-denied" -w '%{http_code}' -H "Origin: $origin" \
    -H 'Content-Type: application/json' --data-binary "@$work/register" "$base/s3")" = 403
grep -q '"code":"csrf_rejected"' "$work/csrf-denied"
post "$work/register" "$base/s3" > "$work/registered"
post "$work/register" "$base/s3" > "$work/retried"
for file in "$registry/$repository.s3.json" "$registry/.$repository.s3-key" "$registry/.$repository.s3-age" "$registry/.$repository.s3-ca"; do
    test "$(stat -c '%u:%g %a' "$file")" = '0:0 600'
done
systemctl restart bbh-agent
request "$base" > "$work/catalog"
python3 - "$work" "$repository" <<'PYTHON'
import json
import sys
from pathlib import Path

work, repository = Path(sys.argv[1]), sys.argv[2]
for name in ('tested', 'registered', 'retried'):
    result = json.loads((work / name).read_bytes())
    assert result['ready'] is True and result['probeCleaned'] is True, name
    assert result.keys() <= {'ready', 'objectLockEnabled', 'probeCleaned'}, name
items = json.loads((work / 'catalog').read_bytes())['repositories']
assert len([item for item in items if item['id'] == repository and item['kind'] == 's3' and item['name'] == 'BBHyper appliance S3']) == 1
PYTHON
echo BBHYPER_INSTALLED_S3_SETUP_OK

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
s3_request() {
    curl --silent --show-error --fail --max-time 15 --cacert "$work/certs/public.crt" \
        --aws-sigv4 'aws:amz:us-east-1:s3' --user "$MINIO_ROOT_USER:$MINIO_ROOT_PASSWORD" \
        -H "x-amz-content-sha256: $empty_sha" "$@"
}
s3_request -X PUT "$s3_url/bbh-appliance-wizard" >/dev/null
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
post_expected() {
    local input=$1 url=$2 output=$3 expected=$4 status code
    status=$(post "$input" "$url" --no-fail -o "$output" -w '%{http_code}') || return
    if [[ $status == "$expected" ]]; then return 0; fi
    code=$(python3 - "$output" <<'PY'
import json
import re
import sys

try:
    with open(sys.argv[1]) as source:
        code = json.load(source).get("code", "")
except (OSError, ValueError, AttributeError):
    code = ""
print(code if isinstance(code, str) and re.fullmatch(r"[a-z0-9_]{1,80}", code) else "unavailable")
PY
)
    printf 'S3 fixture %s returned HTTP %s, expected %s, API code %s.\n' "${input##*/}" "$status" "$expected" "$code" >&2
    return 1
}
base="$origin/api/v1/hosts/$host/backup-repositories"
registry=/etc/bbhyper/backup-repositories
test "$(stat -c '%u:%g %a' "$registry")" = '0:0 700'
test "$(post "$work/invalid" "$base/s3/test" --no-fail -o "$work/rejected" -w '%{http_code}')" = 409
grep -q '"code":"backup_s3_connection_failed"' "$work/rejected"
post_expected "$work/test" "$base/s3/test" "$work/tested" 200
test ! -e "$registry/$repository.s3.json"
test ! -e "$registry/.$repository.s3-key"
test "$(request --no-fail -o "$work/csrf-denied" -w '%{http_code}' -H "Origin: $origin" \
    -H 'Content-Type: application/json' --data-binary "@$work/register" "$base/s3")" = 403
grep -q '"code":"csrf_rejected"' "$work/csrf-denied"
post_expected "$work/register" "$base/s3" "$work/registered" 200
post_expected "$work/register" "$base/s3" "$work/retried" 200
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

if (( $# == 4 )); then exit 0; fi
test "$#" = 7
source_repository=$5
source_point=$6
source_manifest=$7
locked_bucket=bbh-appliance-lock
s3_request -X PUT -H 'x-amz-bucket-object-lock-enabled: true' "$s3_url/$locked_bucket" >/dev/null
locked_repository=$(cat /proc/sys/kernel/random/uuid)
copy_job=$(cat /proc/sys/kernel/random/uuid)
python3 - "$work" "$locked_bucket" "$locked_repository" "$copy_job" "$source_manifest" <<'PYTHON'
import json
import sys
from pathlib import Path

work = Path(sys.argv[1])
bucket, repository, job, manifest = sys.argv[2:]
plain = json.loads((work / 'test').read_bytes())
locked = dict(plain, repositoryId=repository, bucket=bucket, prefix='locked/' + repository, immutableDays=1)
(work / 'plain-lock').write_text(json.dumps(dict(plain, repositoryId=repository, prefix='plain/' + repository, immutableDays=1)))
(work / 'locked-test').write_text(json.dumps(locked))
registered = json.loads((work / 'register').read_bytes())
(work / 'locked-register').write_text(json.dumps(dict(registered, **locked)))
(work / 'locked-copy').write_text(json.dumps({'id': job, 'manifestSha256': manifest, 'destinationRepositoryId': repository}))
PYTHON

test "$(post "$work/plain-lock" "$base/s3/test" --no-fail -o "$work/plain-rejected" -w '%{http_code}')" = 409
grep -q '"code":"backup_s3_object_lock"' "$work/plain-rejected"
post_expected "$work/locked-test" "$base/s3/test" "$work/locked-test-result" 200
grep -q '"objectLockEnabled":true' "$work/locked-test-result"
post_expected "$work/locked-register" "$base/s3" "$work/locked-register-result" 200
grep -q '"objectLockEnabled":true' "$work/locked-register-result"
# Queueing a copy depends on the stored host inventory. Refresh it after the
# deliberate agent restart above before submitting the fixture's copy.
request -X POST -H "Origin: $origin" -H "X-CSRF-Token: $csrf" "$origin/api/v1/hosts/$host/refresh" >/dev/null
post_expected "$work/locked-copy" "$base/$source_repository/points/$source_point/copies" "$work/queued" 202
for attempt in $(seq 1 50); do
    request "$origin/api/v1/jobs/$copy_job" > "$work/copy-job"
    if grep -Fq '"status":"completed"' "$work/copy-job"; then break; fi
    if (( attempt == 50 )) || grep -Eq '"status":"(failed|recovery_required)"' "$work/copy-job"; then
        cat "$work/copy-job" >&2
        exit 1
    fi
    sleep 1
done
python3 - "$work/copy-job" "$locked_repository" "$source_manifest" <<'PYTHON'
import datetime
import json
import sys

file, repository, manifest = sys.argv[1:]
with open(file) as stream:
    job = json.load(stream)
result = job['result']
assert job['kind'] == 'backup.copy', job
assert result['destinationRepositoryId'] == repository and result['manifestSha256'] == manifest, result
retain = datetime.datetime.fromisoformat(result['protectedUntil'])
assert retain > datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(hours=23), result
PYTHON

s3_request "$s3_url/$locked_bucket?versions=" > "$work/versions.xml"
python3 - "$work/versions.xml" "$source_point" > "$work/versions" <<'PYTHON'
import sys
import xml.etree.ElementTree as ET
from urllib.parse import quote

file, point = sys.argv[1:]
rows = [(item.findtext('{*}Key'), item.findtext('{*}VersionId')) for item in ET.parse(file).findall('{*}Version')]
protected = {
    'repository': [(key, version) for key, version in rows if key.endswith('/repository')],
    'point': [(key, version) for key, version in rows if key.endswith('/points/' + point + '.bbh.age')],
    'archive': [(key, version) for key, version in rows if '/archives/' in key and key.endswith('.bbh.age')],
}
assert all(len(value) == 1 for value in protected.values()), rows
for key, version in (value[0] for value in protected.values()):
    assert version and version != 'null', (key, version)
    print(quote(key), quote(version, safe=''), sep='\t')
PYTHON
while IFS=$'\t' read -r key version; do
    object="$s3_url/$locked_bucket/$key"
    s3_request "$object?retention=&versionId=$version" > "$work/retention.xml"
    grep -q '<Mode>COMPLIANCE</Mode>' "$work/retention.xml"
    rejected=$(s3_request --no-fail -X DELETE "$object?versionId=$version" -o "$work/delete-rejected.xml" -w '%{http_code}')
    [[ $rejected == 403 || $rejected == 400 ]]
    grep -Eq '<Code>(AccessDenied|InvalidRequest)</Code>' "$work/delete-rejected.xml"
done < "$work/versions"
echo BBHYPER_INSTALLED_S3_OBJECT_LOCK_OK

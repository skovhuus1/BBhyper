#!/bin/bash
set -euo pipefail
umask 077

# This fixture replaces the management state only inside the disposable
# all-in-one ISO guest. The caller has already created its first administrator.
origin=$1
cookiejar=$2
login=$3
host=$4
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
trap 'printf "Management recovery fixture failed at line %s\n" "$LINENO" >&2' ERR
compute=/usr/lib/bbhyper/bbhyper-compute
source_node=$(< /etc/bbhyper-agent/agent-id)
job=$(< /proc/sys/kernel/random/uuid)
iso_job=$(< /proc/sys/kernel/random/uuid)
vm=$(< /proc/sys/kernel/random/uuid)
psql_native() {
    runuser -u postgres -- psql -X -qAt -v ON_ERROR_STOP=1 "$@"
}
https() {
    curl -fsS --cacert /var/lib/bbhyper/credentials/tls.crt --max-time 10 "$@"
}
wait_for() {
    local expected=$1
    for attempt in {1..45}; do
        if https "$origin/api/v1/session" 2>/dev/null | grep -q "\"setupRequired\":$expected"; then
            return 0
        fi
        sleep 1
    done
    return 1
}

psql_native bbhyper -v job="$job" -v iso_job="$iso_job" -v vm="$vm" -v host="$host" <<'SQL'
INSERT INTO jobs(id,organization_id,actor_id,host_id,kind,request,available_at)
SELECT :'job',u.organization_id,u.id,:'host','vm.power',jsonb_build_object('vmId',:'vm'::text,'action','start'),now()+interval '1 day'
FROM users u WHERE u.username='bbhyper-ci';
INSERT INTO jobs(id,organization_id,actor_id,host_id,kind,request,status,finished_at)
SELECT :'iso_job',u.organization_id,u.id,:'host','vm.finish-installation','{}','completed',now()
FROM users u WHERE u.username='bbhyper-ci';
INSERT INTO iso_cleanup_candidates(job_id,vm_id,cache_id,sha256,available_at)
VALUES (:'iso_job',:'vm',gen_random_uuid(),repeat('0',64),now()+interval '1 day');
SQL
test "$(psql_native bbhyper -c "SELECT status FROM jobs WHERE id='$job'")" = queued

archive="$work/management.age"
key="$work/identity"
recipient=$("$compute" backup offsite-keygen --file "$key")
"$compute" metadata capture --output "$archive" --recipient "$recipient" > "$work/receipt"
sha=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["sha256"])' < "$work/receipt")
recovery=(metadata recover-management --input "$archive" --sha256 "$sha" --source-node "$source_node" --identity-file "$key")
if "$compute" "${recovery[@]}" >"$work/existing" 2>&1; then
    echo 'Management recovery accepted an active installation with registered users.' >&2
    exit 1
fi
grep -Fq 'fresh installation without registered users' "$work/existing"

systemctl stop bbh-web.service bbh-manager.service bbh-agent.service
psql_native postgres -c 'ALTER DATABASE bbhyper RENAME TO bbh_ci_before_system_disk_loss'
psql_native postgres -c 'CREATE DATABASE bbhyper OWNER bbhyper TEMPLATE template0'
mkdir "$work/lost"
lost_credentials=(
    /etc/bbhyper-agent/agent-id /etc/bbhyper-agent/token /etc/bbhyper-agent/tls.crt /etc/bbhyper-agent/tls.key
    /var/lib/bbhyper/credentials/master-key /var/lib/bbhyper/credentials/controller/tls.crt
    /var/lib/bbhyper/credentials/controller/tls.key
)
for entry in "${lost_credentials[@]}"; do
    mv -T -- "$entry" "$work/lost/${entry//\//_}"
done
# The surrounding appliance test already registered a repository on this
# listener. Its credentials belong to that fixture, outside this recovery.
backup_tls=/var/lib/bbhyper/credentials/backup-node
cp -a -- "$backup_tls" "$work/backup-node-tls"
/usr/lib/bbhyper/bbhyper-init
cp -a -- "$work/backup-node-tls/." "$backup_tls/"
test "$(< /etc/bbhyper-agent/agent-id)" != "$source_node"
systemctl start bbh-agent.service bbh-manager.service bbh-web.service
wait_for true

"$compute" "${recovery[@]}" | grep -q '"state":"ready"'
if "$compute" "${recovery[@]}" --apply >"$work/unconfirmed" 2>&1; then
    echo 'Management recovery applied without confirming the source host was stopped.' >&2
    exit 1
fi
grep -Fq -- '--source-stopped' "$work/unconfirmed"
reserved="bbh_pristine_${sha:0:24}"
psql_native postgres -c "CREATE DATABASE $reserved"
if "$compute" "${recovery[@]}" --apply --source-stopped > "$work/collision" 2>&1; then
    echo 'Management recovery accepted an existing reserved database.' >&2
    exit 1
fi
grep -Fq "recovery database name $reserved is already in use" "$work/collision"
test ! -e /var/lib/bbhyper/management-recovery/pending.json
psql_native postgres -c "DROP DATABASE $reserved"

# Keep a connection open through the database swap to exercise a resumable
# failure after the service guard is installed.
psql_native 'dbname=bbhyper application_name=bbh_ci_recovery_blocker' -c 'SELECT pg_sleep(60)' \
    > "$work/blocker" 2>&1 &
blocker=$!
for attempt in {1..20}; do
    if [[ $(psql_native postgres -c "SELECT count(*) FROM pg_stat_activity WHERE application_name='bbh_ci_recovery_blocker'") = 1 ]]; then
        break
    fi
    sleep 1
done
if "$compute" "${recovery[@]}" --apply --source-stopped > "$work/interrupted" 2>&1; then
    echo 'Management recovery swapped the database while a connection was open.' >&2
    exit 1
fi
grep -Fq 'being accessed by other users' "$work/interrupted"
test -f /var/lib/bbhyper/management-recovery/pending.json
"$compute" "${recovery[@]}" | grep -q '"state":"pending"'
systemctl start bbh-agent.service bbh-manager.service bbh-web.service
for unit in bbh-agent.service bbh-manager.service bbh-web.service; do
    if systemctl is-active --quiet "$unit"; then
        echo "Recovery guard did not keep $unit stopped." >&2
        exit 1
    fi
done
psql_native postgres -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name='bbh_ci_recovery_blocker'" | grep -Fxq t
wait "$blocker" || true
"$compute" "${recovery[@]}" --apply --source-stopped > "$work/result"
grep -q '"state":"recovered"' "$work/result"
test "$(< /etc/bbhyper-agent/agent-id)" = "$source_node"
for entry in "${lost_credentials[@]}"; do
    cmp -s -- "$entry" "$work/lost/${entry//\//_}"
done
test "$(psql_native bbhyper -c "SELECT status||':'||error_code FROM jobs WHERE id='$job'")" = recovery_required:management_recovered
test "$(psql_native bbhyper -c "SELECT count(*) FROM job_events WHERE job_id='$job' AND detail='management_recovered'")" = 1
test "$(psql_native bbhyper -c "SELECT disposition FROM iso_cleanup_candidates WHERE job_id='$iso_job'")" = retained
test "$(psql_native bbhyper -c "SELECT count(*) FROM job_events WHERE job_id='$iso_job' AND detail='management_recovered'")" = 1
preserved=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["preservedDatabase"])' < "$work/result")
test "$(psql_native "$preserved" -c 'SELECT count(*) FROM users')" = 0

wait_for false
https -b "$cookiejar" "$origin/api/v1/session" > "$work/previous-session"
python3 -c 'import json,sys; assert not json.load(sys.stdin).get("user")' < "$work/previous-session"
https -H "Origin: $origin" -H 'Content-Type: application/json' --data-binary "@$login" \
    -c "$work/recovered-session" "$origin/api/v1/login" >/dev/null
cp -- "$work/recovered-session" "$cookiejar"
https -b "$cookiejar" "$origin/api/v1/session" | grep -q '"username":"bbhyper-ci"'
for attempt in {1..18}; do
    if https -b "$cookiejar" "$origin/api/v1/inventory" > "$work/inventory" && \
        python3 -c 'import json,sys; assert any(row["id"] == sys.argv[1] and row["status"] == "reachable" for row in json.load(sys.stdin)["hosts"])' "$host" < "$work/inventory"; then
        break
    fi
    sleep 2
done
python3 -c 'import json,sys; assert any(row["id"] == sys.argv[1] and row["status"] == "reachable" for row in json.load(sys.stdin)["hosts"])' "$host" < "$work/inventory"
https -b "$cookiejar" "$origin/api/v1/hosts/$host/quorum" | grep -q '"state":"unconfigured"'
"$compute" "${recovery[@]}" --apply --source-stopped | grep -q '"state":"already-recovered"'
test "$(psql_native bbhyper -c "SELECT count(*) FROM job_events WHERE job_id='$job' AND detail='management_recovered'")" = 1
echo BBHYPER_INSTALLED_MANAGEMENT_RECOVERY_OK

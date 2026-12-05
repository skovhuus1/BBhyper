#!/bin/bash
set -euo pipefail

receipt=$1
address=192.0.2.77
export_id=0b2437a1-5967-4e27-97e4-7fa3c4733eab
archive=4d36db79-3325-45d7-9eac-da978d700d05.bbh.age
agent=/etc/bbhyper-agent
controller=/var/lib/bbhyper/credentials/controller
agent_id=$(< "$agent/agent-id")
export_url="https://$address:9452/v1/repositories/$export_id"
management_url="https://127.0.0.1:9450/v1/native-backup-node/$agent_id"
workspace=$(mktemp -d)
trap 'rm -rf -- "$workspace"' EXIT

agent_request() {
    curl --silent --show-error --max-time 12 --cacert "$agent/tls.crt" \
        --cert "$controller/tls.crt" --key "$controller/tls.key" \
        -H "Authorization: Bearer $(< "$agent/token")" -H "X-BBHyper-Agent-ID: $agent_id" --request PUT "$@"
}
for endpoint in "vms/$export_id" "container-jobs/$export_id"; do
    test "$(agent_request -o /dev/null -w '%{http_code}' --json '{}' \
        "https://127.0.0.1:9450/v1/$endpoint")" = 404
done
if /usr/lib/bbhyper/bbhyper-compute list; then exit 1; fi

action=rotate-token
if [[ ! -s $receipt ]]; then
    # A backup host can acquire its IPv4 address after the agent starts.
    agent_request --json '{"action":"enable"}' "$management_url" |
        python3 -c 'import json,sys; assert json.load(sys.stdin)["code"] == "backup_node_configuration_failed"'
    ip address add "$address/32" dev lo
    agent_request --fail --json '{"action":"enable"}' "$management_url" |
        python3 -c 'import json,sys; state=json.load(sys.stdin); assert state["serving"] and state["origin"] == "https://192.0.2.77:9452"'
    action=create-export
fi
command=$(python3 - "$action" "$export_id" <<'PYTHON'
import json
import sys

action, export_id = sys.argv[1:]
request = {"action": action, "id": export_id}
if action == "create-export":
    request["name"] = "CI dedicated backup"
print(json.dumps(request))
PYTHON
)
export_token=$(agent_request --fail --json "$command" "$management_url" |
    python3 -c 'import json,sys; token=json.load(sys.stdin)["token"]; assert len(token)==43; print(token)')

receiver_call() {
    curl --silent --show-error --max-time 10 --cacert /var/lib/bbhyper/credentials/backup-node/tls.crt \
        -H "Authorization: Bearer $export_token" "$@"
}
printf 'Disposable dedicated backup fixture\n' > "$workspace/payload"
truncate -s 256K "$workspace/payload"
if [[ ! -s $receipt ]]; then
    stage=.bbhyper-webdav-0123456789abcdef0123456789abcdef
    lease=/var/lib/bbhyper/backup-node/.transfer-lock
    receiver_call --fail --max-time 40 --limit-rate 16K --upload-file "$workspace/payload" "$export_url/$stage" &
    transfer=$!
    observed=false
    for attempt in {1..20}; do
        if [[ -f $lease ]] && ! flock -n -x "$lease" true; then
            observed=true
            break
        fi
        sleep 0.25
    done
    test "$observed" = true
    restart_id=6266b222-37fe-44cb-a703-e1176cdda527
    boot_id=$(< /proc/sys/kernel/random/boot_id)
    agent_request --json "$(printf '{"operationId":"%s","bootId":"%s"}' "$restart_id" "$boot_id")" \
        "https://127.0.0.1:9450/v1/host-restarts/$restart_id" |
        python3 -c 'import json,sys; assert json.load(sys.stdin)["code"] == "host_restart_backup_active"'
    test ! -e /run/bbh-update-reboot
    wait "$transfer"
    receiver_call --fail --request MOVE -H 'Overwrite: F' \
        -H "Destination: $export_url/$archive" "$export_url/$stage"
    cat > /etc/systemd/system/bbh-ci-backup-address.service <<'UNIT'
[Unit]
Description=Test address for the disposable backup host
Before=bbh-init.service

[Service]
Type=oneshot
ExecStart=/usr/sbin/ip address add 192.0.2.77/32 dev lo

[Install]
WantedBy=multi-user.target
UNIT
    systemctl enable bbh-ci-backup-address.service
fi
systemctl is-active --quiet bbh-backup-node.service
receiver_call --fail "$export_url/$archive" | cmp "$workspace/payload" -
test "$(curl --silent --show-error --max-time 10 --cacert /var/lib/bbhyper/credentials/backup-node/tls.crt \
    -o /dev/null -w '%{http_code}' "$export_url/$archive")" = 401
grep -Fx 'Backup  active' <<< "$(/usr/lib/bbhyper/bbhyper-console)"

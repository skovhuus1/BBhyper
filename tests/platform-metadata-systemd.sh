#!/bin/bash
set -euo pipefail
umask 077

test "$#" -ge 1
test "$#" -le 3
test "$EUID" = 0
binary=$(realpath -- "$1")
test -x "$binary"
sftp_profile=
s3_profile=
native_profile=
mounted_repository=
if [[ $# == 3 ]]; then
    case "$2" in
        --mounted)
            [[ $3 =~ ^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$ ]]
            mounted_repository=$3
            ;;
        --s3) s3_profile=$(realpath -- "$3") ;;
        --backup-node) native_profile=$(realpath -- "$3") ;;
        *) exit 2 ;;
    esac
elif [[ $# == 2 ]]; then
    sftp_profile=$2
fi

# This fixture uses the normal installed paths on a disposable Linux runner.
units=/etc/systemd/system
service=bbh-platform-metadata.service
timer=bbh-platform-metadata.timer
dropin="$units/$timer.d"
service_dropin="$units/$service.d"
stamp="/var/lib/systemd/timers/stamp-$timer"
for name in /etc/bbhyper /etc/bbhyper-agent /var/lib/bbhyper/credentials /usr/lib/bbhyper \
    "$units/$service" "$units/$timer" "$dropin" "$service_dropin" "$stamp"; do

    if [[ $name == /etc/bbhyper && -n $mounted_repository ]]; then
        test -d /etc/bbhyper/backup-repositories
        test ! -L /etc/bbhyper
        test -z "$(find /etc/bbhyper -mindepth 1 -maxdepth 1 ! -name backup-repositories -print -quit)"
        continue
    fi
    if [[ -e $name || -L $name ]]; then
        printf 'The metadata fixture requires a disposable runner. Found %s\n' "$name" >&2
        exit 1
    fi
done
work=$(mktemp -d)
fixture=$(< /proc/sys/kernel/random/uuid)
cleanup() {
    local status=$?
    if ((status != 0)); then
        journalctl --no-pager -u "$service" -n 40 || true
    fi
    systemctl disable --now "$timer" >/dev/null 2>&1 || true
    systemctl stop "$service" >/dev/null 2>&1 || true
    rm -f -- "$units/$service" "$units/$timer" "$dropin/99-ci.conf" "$service_dropin/99-ci.conf" "$stamp"
    rmdir -- "$dropin" "$service_dropin" 2>/dev/null || true
    for private in /etc/bbhyper /etc/bbhyper-agent /usr/lib/bbhyper; do
        if [[ -f $private/.bbh-metadata-test && $(< "$private/.bbh-metadata-test") == "$fixture" ]]; then
            if [[ $private == /etc/bbhyper && -n $mounted_repository ]]; then
                rm -f -- "$private"/{compute-only,version,metadata-backup.json,.bbh-metadata-test}
                rm -rf -- "$private/vms"
            else
                rm -rf -- "$private"
            fi
        fi
    done
    rm -rf -- "$work"
    systemctl daemon-reload || true
}
trap cleanup EXIT
for private in /etc/bbhyper /etc/bbhyper-agent /usr/lib/bbhyper; do
    if [[ $private != /etc/bbhyper || -z $mounted_repository ]]; then
        mkdir -m 0755 -- "$private"
    fi
    printf '%s\n' "$fixture" > "$private/.bbh-metadata-test"
done
install -m 0755 -- "$binary" /usr/lib/bbhyper/bbhyper-compute
compute=/usr/lib/bbhyper/bbhyper-compute
mkdir -m 0700 /etc/bbhyper/vms "$work/repository"
touch /etc/bbhyper/compute-only
printf '%s\n' 'BBHyper 0.1.0-dev.145' > /etc/bbhyper/version
printf '%s\n' "$fixture" > /etc/bbhyper-agent/agent-id
printf '%s\n' '{"name":"test","disk":"preserved"}' > /etc/bbhyper/vms/fixture.json

public=$("$compute" backup offsite-keygen --file "$work/offline.age-key")
if [[ -n $native_profile ]]; then
    repository=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["repositoryId"])' "$native_profile")
    "$compute" backup native-register --file "$native_profile"
    "$compute" metadata schedule --backup-node "$repository" --recipient "$public"
elif [[ -n $s3_profile ]]; then
    repository=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["id"])' "$s3_profile")
    "$compute" backup s3-register --file "$s3_profile"
    "$compute" metadata schedule --s3 "$repository" --recipient "$public"
elif [[ -n $mounted_repository ]]; then
    repository=$mounted_repository
    "$compute" metadata schedule --repository "$repository" --recipient "$public"
elif [[ -z $sftp_profile ]]; then
    repository=$(< /proc/sys/kernel/random/uuid)
    "$compute" backup init --repository "$work/repository"
    "$compute" backup register --repository "$work/repository" --id "$repository" --name "Metadata fixture"
    "$compute" metadata schedule --repository "$repository" --recipient "$public"
    receipt_directory="$work/repository/platform-metadata"
else
    repository=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["id"])' "$sftp_profile")
    receipt_directory=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["remotePath"])' "$sftp_profile")
    "$compute" backup sftp-register --file "$sftp_profile"
    cat > "$work/legacy-service" <<'SERVICE'
[Unit]
Description=BBHyper encrypted platform metadata backup
ConditionKernelCommandLine=!boot=live
ConditionPathExists=/etc/bbhyper/metadata-backup.json
AssertPathExists=!/run/bbh-update-reboot
After=local-fs.target remote-fs.target bbh-init.service postgresql@17-main.service
StartLimitIntervalSec=3h
StartLimitBurst=7

[Service]
Type=oneshot
UMask=0077
TimeoutStartSec=12h
Restart=on-failure
RestartSec=10min
ExecStart=/usr/lib/bbhyper/bbhyper-compute metadata run-scheduled
ProtectSystem=full
PrivateNetwork=yes
NoNewPrivileges=yes
RestrictAddressFamilies=AF_UNIX AF_NETLINK
SERVICE
    install -m 0644 -- "$work/legacy-service" "$units/$service"
    printf '# local configuration\n' >> "$units/$service"
    if "$compute" metadata schedule --sftp "$repository" --recipient "$public" > "$work/custom-check" 2>&1; then
        echo 'A customized service was overwritten.' >&2
        exit 1
    fi
    grep -Fq 'has local changes' "$work/custom-check"
    grep -Fxq '# local configuration' "$units/$service"
    test ! -e /etc/bbhyper/metadata-backup.json
    install -m 0644 -- "$work/legacy-service" "$units/$service"
    systemctl daemon-reload
    "$compute" metadata schedule --sftp "$repository" --recipient "$public"
    grep -Fxq 'RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_INET AF_INET6' "$units/$service"
    echo BBHYPER_METADATA_LEGACY_UNIT_UPGRADE_OK
fi
systemctl is-enabled --quiet "$timer"
systemctl is-active --quiet "$timer"
test "$(stat -c '%a' /etc/bbhyper/metadata-backup.json)" = 600
systemctl stop "$timer"

mkdir -- "$dropin" "$service_dropin"
printf '[Service]\nRestartSec=3s\n' > "$service_dropin/99-ci.conf"
cat > "$dropin/99-ci.conf" <<'TIMER'
[Timer]
OnCalendar=
OnActiveSec=1s
Persistent=no
RandomizedDelaySec=0
TIMER
systemctl daemon-reload
journal_start=$(date '+%F %T.%6N')
if [[ -z $sftp_profile && -z $mounted_repository && -z $s3_profile && -z $native_profile ]]; then
    exec {repository_lock}<"$work/repository"
    flock --exclusive "$repository_lock"
    systemctl start "$timer"
    state=
    for ((attempt=0; attempt<60; attempt++)); do
        state=$(systemctl show --property=SubState --value "$service")
        if [[ $state == auto-restart ]]; then break; fi
        sleep 0.2
    done
    test "$state" = auto-restart
    flock --unlock "$repository_lock"
    exec {repository_lock}<&-
else
    systemctl start "$timer"
fi

if [[ -n $mounted_repository || -n $s3_profile || -n $native_profile ]]; then
    journal_receipts() {
        journalctl --no-pager -u "$service" --since "$journal_start" -o cat | python3 -c '
import json, sys

for line in sys.stdin:
    if not line.startswith("{"):
        continue
    receipt = json.loads(line)
    if receipt.get("repository") == sys.argv[1] and receipt.get("node") == sys.argv[2]:
        print(receipt["generation"], receipt["sha256"])
' "$repository" "$fixture"
    }
    for ((attempt=0; attempt<60; attempt++)); do
        mapfile -t receipts < <(journal_receipts)
        if (( ${#receipts[@]} == 1 )); then break; fi
        sleep 1
    done
    test "${#receipts[@]}" = 1
    first_receipt=${receipts[0]}
    systemctl stop "$timer"
    systemctl start "$service"
    for ((attempt=0; attempt<60; attempt++)); do
        mapfile -t receipts < <(journal_receipts)
        if (( ${#receipts[@]} == 2 )); then break; fi
        sleep 1
    done
    test "${#receipts[@]}" = 2
    test "${receipts[1]}" = "$first_receipt"
    read -r generation sha <<< "$first_receipt"
    archive="$work/recovered.age"
    if [[ -n $native_profile ]]; then
        "$compute" metadata fetch-backup-node --backup-node "$repository" --id "$generation" --sha256 "$sha" --output "$archive"
    elif [[ -n $s3_profile ]]; then
        "$compute" metadata fetch-s3 --s3 "$repository" --id "$generation" --sha256 "$sha" --output "$archive"
    else
        "$compute" metadata fetch-mounted --repository "$repository" --id "$generation" --sha256 "$sha" --output "$archive"
    fi
else
    shopt -s nullglob
    for ((attempt=0; attempt<60; attempt++)); do
        receipts=("$receipt_directory"/*/receipt.json)
        if (( ${#receipts[@]} == 1 )); then break; fi
        sleep 1
    done
    test "${#receipts[@]}" = 1
    systemctl stop "$timer"
    systemctl start "$service"
    receipts=("$receipt_directory"/*/receipt.json)
    test "${#receipts[@]}" = 1
    published=$(dirname -- "${receipts[0]}")
    sha=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["sha256"])' "${receipts[0]}")
    archive="$published/metadata.age"
    if [[ -n $sftp_profile ]]; then
        generation=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["generation"])' "${receipts[0]}")
        archive="$work/recovered.age"
        "$compute" metadata fetch-sftp --sftp "$repository" --id "$generation" --sha256 "$sha" --output "$archive"
    fi
fi
"$compute" metadata stage --input "$archive" --sha256 "$sha" \
    --identity-file "$work/offline.age-key" --output "$work/recovered"
cmp /etc/bbhyper/vms/fixture.json "$work/recovered/node/etc/bbhyper/vms/fixture.json"
if [[ -n $native_profile ]]; then
    echo BBHYPER_METADATA_TIMER_NATIVE_NODE_OK
elif [[ -n $s3_profile ]]; then
    echo BBHYPER_METADATA_TIMER_S3_OK
elif [[ -n $mounted_repository ]]; then
    echo BBHYPER_METADATA_TIMER_MOUNTED_OK
elif [[ -n $sftp_profile ]]; then
    echo BBHYPER_METADATA_TIMER_SFTP_OK
else
    echo BBHYPER_METADATA_TIMER_REPOSITORY_OK
fi

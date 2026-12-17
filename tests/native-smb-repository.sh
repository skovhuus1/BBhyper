#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

probe=$1
[[ -x $probe ]]
metadata=()
if [[ -n ${2:-} ]]; then
    binary=$(realpath -- "$2")
    test -x "$binary"
    script=$(realpath -- "$(dirname -- "$0")/platform-metadata-systemd.sh")
    metadata+=(--setenv="BBHYPER_TEST_METADATA_COMPUTE=$binary" --setenv="BBHYPER_TEST_METADATA_TIMER=$script")
fi
user=bbhcifsfixture
if id "$user" >/dev/null 2>&1; then
    echo 'The SMB repository test requires a disposable host without the fixture account.' >&2
    exit 1
fi
work=$(mktemp -d /srv/bbh-ci-smb.XXXXXX)
unit="${work##*/}.service"
registry=/etc/bbhyper/backup-repositories
smb_pid=
created_user=false
initially_active=false
if systemctl is-active --quiet smbd.service; then initially_active=true; fi
cleanup() {
    local status=$?
    if (( status != 0 )); then
        journalctl --no-pager -u "$unit" --lines 50 >&2 || true
        journalctl --no-pager --unit='bbhyper-activate-backup-*.service' --lines 30 >&2 || true
        tail -n 50 "$work/smb.log" >&2 || true
        findmnt -t cifs,smb3 >&2 || true
    fi
    if [[ -n $smb_pid ]]; then
        kill "$smb_pid" 2>/dev/null || true
        wait "$smb_pid" 2>/dev/null || true
    fi
    if [[ $created_user == true ]]; then userdel "$user" || true; fi
    rm -rf -- "$work"
    if [[ $initially_active == true ]]; then systemctl start smbd.service || true; fi
}
trap cleanup EXIT

chmod 0755 "$work"
install -m 0755 "$probe" "$work/probe.test"
if [[ -n ${binary:-} ]]; then
    install -m 0755 "$binary" "$work/link-probe"
    metadata+=(--setenv="BBHYPER_TEST_STORAGE_LINK=$work/link-probe")
fi
install -d -m 0700 "$registry" /mnt/bbhyper-backups "$work/private" "$work/state" "$work/cache" "$work/lock" "$work/pid"
useradd --system --no-create-home --shell /usr/sbin/nologin "$user"
created_user=true
install -d -o "$user" -g "$(id -gn "$user")" -m 0700 "$work/share" "$work/share/backup data"
cat > "$work/smb.conf" <<SMB
[global]
workgroup = BBHCI
server role = standalone server
interfaces = 127.0.0.1
bind interfaces only = yes
smb ports = 445
server min protocol = SMB3_00
smb encrypt = required
map to guest = Never
private dir = $work/private
state directory = $work/state
cache directory = $work/cache
lock directory = $work/lock
pid directory = $work/pid
[backup]
path = $work/share
valid users = $user
read only = no
follow symlinks = no
wide links = no
SMB
password="$(openssl rand -hex 18)=fixture,pass"
printf '%s' "$password" > "$work/password"
printf '%s\n%s\n' "$password" "$password" | smbpasswd -c "$work/smb.conf" -s -a "$user" >/dev/null
unset password
if [[ $initially_active == true ]]; then systemctl stop smbd.service; fi
setsid smbd --foreground --no-process-group --debug-stdout --configfile "$work/smb.conf" > "$work/smb.log" 2>&1 &
smb_pid=$!
for attempt in $(seq 1 20); do
    if bash -c 'exec 3<>/dev/tcp/127.0.0.1/445' 2>/dev/null; then break; fi
    if (( attempt == 20 )) || ! kill -0 "$smb_pid" 2>/dev/null; then exit 1; fi
    sleep 1
done

systemd-run --unit "$unit" --quiet --collect --wait --pipe --service-type=exec \
    --property=NoNewPrivileges=yes --property=ProtectSystem=strict --property=ProtectHome=yes \
    --property=PrivateTmp=yes --property="ReadWritePaths=$registry" \
    --property=ProtectKernelTunables=yes --property=ProtectKernelModules=yes --property=ProtectControlGroups=yes \
    '--property=RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK' \
    --setenv="BBHYPER_TEST_SMB_SETUP_CREDENTIALS=$work/password" --setenv="BBHYPER_TEST_SMB_SETUP_SERVER_DIR=$work/share" \
    "${metadata[@]}" "$work/probe.test" -test.v -test.run '^Test(SMBConnectionRequest|NativeSMBRepositorySetup)$' -test.timeout 150s
echo BBHYPER_NATIVE_SMB_SETUP_SYSTEMD_OK

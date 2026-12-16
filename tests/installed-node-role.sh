#!/bin/bash
set -euo pipefail

trap 'echo BBHYPER_INSTALLED_SMOKE_FAILED >&2' ERR
umask 077
role=$(< /usr/lib/bbhyper/bbh-ci-role)
case "$role" in compute|backup|quorum) ;; *) exit 1 ;; esac
test "$(stat -c '%u:%a' "/etc/bbhyper/$role-only")" = 0:644
for service in bbh-init.service bbh-agent.service ssh.service openvswitch-switch.service bbh-managed-join.timer; do
    systemctl is-active --quiet "$service"
done
for service in bbh-web.service bbh-manager.service bbh-state.service bbh-db-init.service \
    postgresql@17-main.service bbh-refresh-management.timer; do
    test "$(systemctl show "$service" --property=ActiveState --value)" = inactive
done
test -z "$(ss -H -ltn 'sport = :443 or sport = :5432 or sport = :6379')"
for file in /etc/bbhyper/manager.env /etc/bbhyper/setup-token.conf /var/lib/bbhyper/credentials/initial-account \
    /var/lib/bbhyper/credentials/master-key /var/lib/bbhyper/credentials/bootstrap-token; do
    test ! -e "$file"
done
if [[ -f /usr/lib/bbhyper/bbh-ci-managed-join-sha ]]; then
    profile=/etc/bbhyper/management-join.json
    test "$(stat -c '%u:%a' "$profile")" = 0:600
    test "$(sha256sum "$profile" | cut -d ' ' -f 1)" = "$(< /usr/lib/bbhyper/bbh-ci-managed-join-sha)"
fi

passwd --status bbhyper-ci | awk '$2 == "P" {enabled = 1} END {exit !enabled}'

agent=/etc/bbhyper-agent
controller=/var/lib/bbhyper/credentials/controller
inventory=$(curl --silent --show-error --fail --max-time 12 --cacert "$agent/tls.crt" \
    --cert "$controller/tls.crt" --key "$controller/tls.key" \
    -H "Authorization: Bearer $(< "$agent/token")" https://127.0.0.1:9450/v1/inventory)
python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["capabilities"]["installationRole"] == sys.argv[1]; assert data["capabilities"]["qemu"]["available"] == (sys.argv[1] == "compute")' \
    "$role" <<< "$inventory"
summary=$(/usr/lib/bbhyper/bbhyper-console)
grep -Fx "Role  $role" <<< "$summary"
grep -Fx 'Join  pending' <<< "$summary"
test -z "$(sed -n '/^Web /p' <<< "$summary")"

boot_id=$(< /proc/sys/kernel/random/boot_id)
receipt="/var/lib/bbhyper/bbh-ci-$role-boot"
test "$(stat -c %s /etc/hostid)" -eq 4
zfs_host_id=$(hostid)
[[ $zfs_host_id =~ ^[0-9a-f]{8}$ && $zfs_host_id != 00000000 ]]
test "$(systemctl show --property=UnitFileState --value zfs-import-scan.service)" = disabled
if [[ $role == compute ]]; then
    test -x /usr/bin/slirp4netns
    systemctl is-enabled --quiet bbh-guest-internet.service
    systemctl is-active --quiet bbh-guest-internet.service
    test -c /dev/zfs
    test ! -e /var/lib/dkms/mok.key
    pool=bbhcisystemzfs
    pool_dir=/var/lib/bbhyper/bbh-ci-openzfs
    if [[ ! -s $receipt ]]; then
        install -d -m 0700 "$pool_dir"
        truncate -s 256M "$pool_dir/first.img" "$pool_dir/second.img"
        zpool create -o ashift=12 -O mountpoint=none "$pool" mirror "$pool_dir/first.img" "$pool_dir/second.img"
        zpool get -Hp -o value guid "$pool" > "$pool_dir/guid"
        zfs create -o compression=lz4 -o mountpoint=none "$pool/write-check"
        echo BBHYPER_INSTALLED_OPENZFS_MIRROR_CREATED
    else
        test "$(zpool get -Hp -o value guid "$pool")" = "$(< "$pool_dir/guid")"
        zpool status "$pool" | grep -Eq 'mirror-0[[:space:]]+ONLINE'
        test "$(zfs get -H -o value compression "$pool/write-check")" = lz4
        zpool destroy "$pool"
        echo BBHYPER_INSTALLED_OPENZFS_MIRROR_REIMPORTED
        if [[ -f /usr/lib/bbhyper/bbh-ci-managed-join-sha ]]; then
            # Deliberately leave management unreachable until the second
            # boot. Use the original profile from the read-only medium.
            nic=$(grep -lFx '52:54:00:bb:06:63' /sys/class/net/*/address)
            nic=${nic%/address}
            nic=${nic##*/}
            ip link set "$nic" up
            ip address add 192.0.2.45/24 dev "$nic"
            systemctl reset-failed bbh-managed-join.service || true
            systemctl start bbh-managed-join.service
            test ! -e "$profile"
            test -s /etc/bbhyper-agent/managed/enrolled.json
            /usr/lib/bbhyper/bbhyper-console | grep -Fx 'Join  registered'
            echo BBHYPER_COMPUTE_MEDIA_ENROLLMENT_OK
        fi
    fi
elif [[ $role == backup ]]; then
    /usr/lib/bbhyper/bbh-ci-backup-receiver "$receipt"
elif [[ $role == quorum ]]; then
    /usr/lib/bbhyper/bbh-ci-quorum-member "$receipt"
fi
if [[ ! -s $receipt ]]; then
    echo "$boot_id" > "$receipt"
    printf 'BBHYPER_INSTALLED_ZFS_HOST_ID %s %s first-boot\n' "$role" "$zfs_host_id"
    echo "BBHYPER_${role^^}_ROLE_FIRST_BOOT_OK"
    systemctl reboot --no-block
else
    test "$boot_id" != "$(< "$receipt")"
    printf 'BBHYPER_INSTALLED_ZFS_HOST_ID %s %s reboot\n' "$role" "$zfs_host_id"
    echo "BBHYPER_${role^^}_ROLE_REBOOT_OK"
fi

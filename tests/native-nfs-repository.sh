#!/usr/bin/env bash
set -Eeuo pipefail

probe=$1
[[ -x $probe ]]
metadata=()
if [[ -n ${2:-} ]]; then
    binary=$(realpath -- "$2")
    test -x "$binary"
    script=$(realpath -- "$(dirname -- "$0")/platform-metadata-systemd.sh")
    metadata+=(--setenv="BBHYPER_TEST_METADATA_COMPUTE=$binary" --setenv="BBHYPER_TEST_METADATA_TIMER=$script")
fi
if [[ -n $(exportfs -s) ]]; then
    echo 'The NFS repository test requires a disposable host without existing exports.' >&2
    exit 1
fi
work=$(mktemp -d /srv/bbh-ci-nfs.XXXXXX)
started=$(date --iso-8601=seconds)
id=${work##*/}
exports="/etc/exports.d/$id.exports"
config="/etc/nfs.conf.d/$id.conf"
unit="$id.service"
registry=/etc/bbhyper/backup-repositories
initially_active=false
if systemctl is-active --quiet nfs-server.service; then initially_active=true; fi
cleanup() {
    local status=$?
    if (( status != 0 )); then
        journalctl --no-pager -u "$unit" -u nfs-server.service --lines 50 >&2 || true
        journalctl --no-pager --unit='mnt-bbhyper*.mount' --lines 30 >&2 || true
        journalctl --no-pager --unit='bbhyper-activate-backup-*.service' --lines 30 >&2 || true
        journalctl --no-pager --since "$started" --priority warning --lines 50 >&2 || true
        findmnt -t nfs,nfs4 >&2 || true
    fi
    rm -f -- "$exports" "$config"
    exportfs -ra || true
    if [[ $initially_active == true ]]; then
        systemctl restart nfs-server.service || true
    else
        systemctl stop nfs-server.service || true
    fi
    rm -rf -- "$work"
}
trap cleanup EXIT

chmod 0755 "$work"
install -m 0755 "$probe" "$work/probe.test"
if [[ -n ${binary:-} ]]; then
    install -m 0755 "$binary" "$work/link-probe"
    metadata+=(--setenv="BBHYPER_TEST_STORAGE_LINK=$work/link-probe")
fi
install -d -o nobody -g nogroup -m 0700 "$work/share"
install -d -m 0700 "$registry" /mnt/bbhyper-backups
install -d -m 0755 /etc/exports.d /etc/nfs.conf.d
printf '%s\n' "${work}/share 127.0.0.1(rw,sync,fsid=0,no_subtree_check,root_squash)" > "$exports"
printf '%s\n' '[nfsd]' 'host=127.0.0.1' > "$config"
systemctl restart nfs-server.service
exportfs -ra

systemd-run --unit "$unit" --quiet --collect --wait --pipe --service-type=exec \
    --property=NoNewPrivileges=yes --property=ProtectSystem=strict --property=ProtectHome=yes \
    --property=PrivateTmp=yes --property="ReadWritePaths=$registry" \
    --property=ProtectKernelTunables=yes --property=ProtectKernelModules=yes --property=ProtectControlGroups=yes \
    '--property=RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK' \
    --setenv=BBHYPER_TEST_NFS_SETUP_EXPORT=/ --setenv="BBHYPER_TEST_NFS_SETUP_SERVER_DIR=$work/share" \
    "${metadata[@]}" "$work/probe.test" -test.v -test.run '^Test(NFSConnectionRequest|NativeNFSRepositorySetup)$' -test.timeout 150s
echo BBHYPER_NATIVE_NFS_SETUP_SYSTEMD_OK

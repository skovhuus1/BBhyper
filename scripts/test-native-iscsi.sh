#!/bin/bash
set -euo pipefail
[[ $EUID == 0 && ${BBHYPER_TEST_ISCSI:-} == 1 && ! -e /etc/bbhyper/storage-links/ci-iscsi.json ]]
bin=$(realpath "$1")
tmp=$(mktemp -d)
iqn="iqn.2026-01.test.example:bbh-$(cat /proc/sys/kernel/random/uuid)"
portal=127.0.0.1:3260
mkdir "$tmp/store"
node=(iscsiadm -m node -T "$iqn" -p "$portal")
cleanup() {
  set +e
  if mountpoint -q "$tmp/store"; then umount "$tmp/store" || return; fi
  "${node[@]}" --logout
  "${node[@]}" -o delete
  if [[ -n ${created:-} ]]; then
    tgtadm --lld iscsi --mode target --op delete --tid 817
  fi
  if [[ -n ${registered:-} ]]; then "$bin" storage-link forget ci-iscsi; fi
  rm -f "$tmp/lun" "$tmp/report"
  rmdir "$tmp/store" "$tmp"
}
trap cleanup EXIT
modprobe iscsi_tcp
systemctl start iscsid tgt
truncate -s 256M "$tmp/lun"
mkfs.ext4 -q "$tmp/lun"
uuid=$(blkid -p -s UUID -o value "$tmp/lun")
[[ -n $uuid ]]
tgtadm --lld iscsi --mode target --op new --tid 817 --targetname "$iqn"
created=yes
tgtadm --lld iscsi --mode logicalunit --op new --tid 817 --lun 1 --backing-store "$tmp/lun"
tgtadm --lld iscsi --mode target --op bind --tid 817 --initiator-address 127.0.0.1
"${node[@]}" -o new
attach(){
  "${node[@]}" --login
  for i in {1..60}; do
    udevadm settle
    [[ -b /dev/disk/by-uuid/$uuid ]] && break
    sleep .5
  done
  disk=$(realpath -e "/dev/disk/by-uuid/$uuid")
  [[ $(readlink -f "/sys/class/block/${disk##*/}") == */session*/target* ]]
  mount -o nodev,nosuid,noexec "$disk" "$tmp/store"
}
attach
"$bin" storage-link register ci-iscsi iscsi "$tmp/store"
registered=yes
"$bin" storage-link check ci-iscsi | jq -e '.state=="online" and .freeBytes>0'
printf 'durable' > "$tmp/store/marker"
umount "$tmp/store"
"${node[@]}" --logout
if "$bin" storage-link check ci-iscsi > "$tmp/report"; then exit 1; fi
jq -e '.state=="unavailable"' "$tmp/report"
attach
"$bin" storage-link check ci-iscsi | jq -e '.state=="online" and .freeBytes>0'
[[ $(cat "$tmp/store/marker") == durable ]]
echo BBHYPER_ISCSI_RECONNECT_OK

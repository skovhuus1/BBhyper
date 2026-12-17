#!/bin/bash
set -euo pipefail
[[ $EUID == 0 && ${BBHYPER_TEST_FCOE:-} == 1 && ! -e /etc/bbhyper/storage-links/ci-fc.json ]]
bin=$(realpath "$1")
modprobe fcoe
modprobe tcm_fc
modprobe target_core_file
base=/sys/kernel/config/target
[[ -d $base/core && ! -e $base/core/fileio_817 ]]
tmp=$(mktemp -d)
mkdir "$tmp/store"
ip link add bbhfc0 type veth peer name bbhfc1
ports=()
cleanup() {
  set +e
  if mountpoint -q "$tmp/store"; then umount "$tmp/store" || return; fi
  if [[ -n ${registered:-} ]]; then "$bin" storage-link forget ci-fc; fi
  if [[ -n ${owned:-} ]]; then
    rm -f "$acl/lun_1/link" "$pg/lun/lun_1/link"
    rmdir "$acl/lun_1" "$acl" "$pg/lun/lun_1" "$pg" "$target"
  fi
  if [[ -n ${allocated:-} ]]; then rmdir "$hba/store" "$hba"; fi
  for dev in "${ports[@]}"; do echo "$dev" >/sys/bus/fcoe/ctlr_destroy; done
  ip link del bbhfc0
  rm -f "$tmp/lun" "$tmp/report"
  rmdir "$tmp/store" "$tmp"
}
trap cleanup EXIT
for dev in bbhfc0 bbhfc1; do
  ip link set "$dev" mtu 2500 promisc on up
done
for dev in bbhfc0 bbhfc1; do
  echo "$dev" >/sys/bus/fcoe/ctlr_create
  ports+=("$dev")
  dir=$(find "/sys/devices/virtual/net/$dev" -type d -name 'ctlr_*' -print -quit)
  [[ -n $dir ]]
  echo VN2VN >"$dir/mode"
  ctrl+=("$dir")
  port=$(cat "$(find "/sys/devices/virtual/net/$dev" -path '*/fc_host/host*/port_name' -print -quit)")
  [[ $port =~ ^0x[0-9a-f]{16}$ ]]
  wwpn+=("$(sed 's/../&:/g;s/:$//' <<<"${port#0x}")")
done
truncate -s 256M "$tmp/lun"
mkfs.ext4 -q "$tmp/lun"
uuid=$(blkid -p -s UUID -o value "$tmp/lun")
[[ -n $uuid ]]
hba=$base/core/fileio_817
mkdir "$hba"
allocated=yes
mkdir "$hba/store"
echo "fd_dev_name=$tmp/lun,fd_dev_size=268435456" >"$hba/store/control"
echo 1 >"$hba/store/enable"
echo "$uuid" >"$hba/store/wwn/vpd_unit_serial"
mkdir -p "$base/fc"
target=$base/fc/${wwpn[1]}
pg=$target/tpgt_1
acl=$pg/acls/${wwpn[0]}
mkdir "$target"
owned=yes
mkdir "$pg" "$pg/lun/lun_1" "$acl" "$acl/lun_1"
ln -s "$hba/store" "$pg/lun/lun_1/link"
ln -s "$pg/lun/lun_1" "$acl/lun_1/link"
echo 1 >"${ctrl[1]}/enabled"
attach() {
  echo 1 >"${ctrl[0]}/enabled"
  for i in {1..90}; do
    udevadm settle
    if [[ -b /dev/disk/by-uuid/$uuid ]]; then
      disk=$(realpath -e "/dev/disk/by-uuid/$uuid")
      path=$(realpath -e "/sys/class/block/${disk##*/}")
      [[ $path == /sys/devices/virtual/net/bbhfc0/*/rport-*/target* ]]
      rport=${path%/target*}
      if [[ $(cat "/sys/class/fc_remote_ports/${rport##*/}/port_state") == Online ]]; then
        mount -o nodev,nosuid,noexec "$disk" "$tmp/store"
        return
      fi
    fi
    sleep 1
  done
  cat /sys/class/fc_host/*/port_state
  dmesg | grep -Ei "fcoe|rport|scsi host|tcm_fc" | tail -n 25
  return 1
}
attach
"$bin" storage-link register ci-fc fc "$tmp/store"
registered=yes
"$bin" storage-link check ci-fc | jq -e '.state=="online" and .freeBytes>0'
echo durable >"$tmp/store/marker"
umount "$tmp/store"
echo 0 >"${ctrl[0]}/enabled"
if "$bin" storage-link check ci-fc >"$tmp/report"; then exit 1; fi
jq -e '.state=="unavailable"' "$tmp/report"
sleep 3
attach
"$bin" storage-link check ci-fc | jq -e '.state=="online" and .freeBytes>0'
[[ $(cat "$tmp/store/marker") == durable ]]
echo BBHYPER_FCOE_RECONNECT_OK

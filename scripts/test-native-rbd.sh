#!/bin/bash
set -euo pipefail
[[ $EUID == 0 && ${BBHYPER_TEST_CEPH:-} == 1 && ! -e /etc/ceph/ceph.conf && ! -e /etc/bbhyper/storage-links/ci-rbd.json ]]
bin=$(realpath "$1")
tmp=$(mktemp -d)
mkdir "$tmp/store"
cleanup(){
  set +e
  if [[ -n ${paused:-} ]]; then kill -CONT "$paused"; fi
  if [[ -n ${guest:-} ]]; then kill "$guest"; wait "$guest"; fi
  if mountpoint -q "$tmp/store"; then umount "$tmp/store" || return; fi
  if [[ -n ${device:-} ]]; then rbd unmap "$device"; fi
  if [[ -n ${registered:-} ]]; then "$bin" storage-link forget ci-rbd; fi
}
trap cleanup EXIT
modprobe rbd
snap install microceph
/snap/bin/microceph cluster bootstrap
/snap/bin/microceph disk add loop,2G,3
cephci(){ /snap/bin/microceph.ceph "$@"; }
# The three test OSDs reside on one runner. Count independent OSD
# reports instead of requiring two distinct physical hosts.
cephci config set mon mon_osd_reporter_subtree_level osd
cephci osd crush rule create-replicated ci default osd
cephci osd pool create bbhtest 8 8 replicated ci
cephci osd pool set bbhtest size 3
cephci osd pool set bbhtest min_size 2
cephci osd pool application enable bbhtest rbd
mkdir -p /etc/ceph
conf=/var/snap/microceph/current/conf
install -m 644 "$conf/ceph.conf" /etc/ceph/ceph.conf
umask 077
cephci auth get-or-create client.bbh-observer mon 'allow r' mgr 'allow r' > /etc/ceph/ceph.client.bbh-observer.keyring
rbdci(){ rbd --keyring "$conf/ceph.client.admin.keyring" "$@"; }
rbdci pool init bbhtest
rbdci create bbhtest/guest --size 384 --image-feature layering
device=$(rbdci map bbhtest/guest)
[[ $device =~ ^/dev/rbd[0-9]+$ ]]
sys=/sys/bus/rbd/devices/${device#/dev/rbd}
[[ $(cat "$sys/name") == guest && $(cat "$sys/pool") == bbhtest && $(cat "$sys/cluster_fsid") == "$(cephci fsid)" ]]
mkfs.ext4 -q "$device"
mount -o nodev,nosuid,noexec "$device" "$tmp/store"
"$bin" storage-link register ci-rbd rbd "$tmp/store"
registered=yes
as --32 -o "$tmp/boot.o" compute-engine/testdata/live-disk-guest.s
disk=$tmp/store/guest.raw
ld -m elf_i386 -Ttext 0x7c00 --oformat binary -o "$disk" "$tmp/boot.o"
truncate -s 64M "$disk"
mkfifo "$tmp/in" "$tmp/out"
exec 3<>"$tmp/in" 4<>"$tmp/out"
qemu-system-x86_64 -accel kvm -m 128 -display none -nic none -monitor none -serial stdio -drive "file=$disk,format=raw,if=ide,cache=directsync" <&3 >&4 &
guest=$!
ack(){ local result; IFS= read -r -t 45 -n 1 result <&4; [[ $result == "$1" ]]; }
write_guest(){ printf %s "$1" >&3; ack "$1"; }
ack B
write_guest X
clean(){
  for i in {1..75}; do
    if cephci status -f json | jq -e '.osdmap.num_up_osds==3 and (.pgmap.pgs_by_state|length)==1 and .pgmap.pgs_by_state[0].state_name=="active+clean"' >/dev/null; then return; fi
    sleep 2
  done
  cephci status; return 1
}
clean
mapfile -t osds < <(pgrep -x ceph-osd)
[[ ${#osds[@]} == 3 ]]
paused=${osds[0]}
kill -STOP "$paused"
for i in {1..60}; do
  if cephci status -f json | jq -e '.osdmap.num_up_osds==2' >/dev/null; then break; fi
  sleep 2
done
cephci status
cephci status -f json | jq -e '.osdmap.num_up_osds==2'
cephci health detail -f json | jq -e '.checks.OSD_DOWN != null'
"$bin" storage-link check ci-rbd | tee "$tmp/report" | jq -e '.state=="online" and (.health=="warning" or .health=="error")'
write_guest Y
kill -CONT "$paused"
paused=
clean
cephci status
[[ $(dd if="$disk" iflag=direct bs=4096 skip=1 count=1 status=none | od -An -N1 -tu1 | tr -d ' ') == 89 ]]
write_guest Z
kill "$guest"
wait "$guest" || true
guest=
umount "$tmp/store"
mount -o nodev,nosuid,noexec "$device" "$tmp/store"
[[ $(dd if="$disk" bs=1 skip=4096 count=1 status=none) == Z ]]
"$bin" storage-link check ci-rbd | jq -e '.state=="online" and .health!="unknown"'
echo BBHYPER_RBD_GUEST_RECOVERY_OK

#!/bin/bash
set -euo pipefail
umask 077

probe=$(realpath -- "$1")
test "$(id -u)" = 0
test "${BBHYPER_TEST_SCSI_TAPE:-}" = 1
test -x "$probe"
work=$(mktemp -d)
portal=127.0.0.1:53260
target="iqn.2026-12.test.bbhyper:vtl-${work##*.}"
control=30261
tgt_pid=
alias_path=
cleanup() {
    if [[ -n $alias_path ]]; then rm -f -- "$alias_path"; fi
    timeout -k 2s 5s iscsiadm -m node -T "$target" -p "$portal" --logout >/dev/null 2>&1 || true
    timeout -k 2s 5s iscsiadm -m node -T "$target" -p "$portal" -o delete >/dev/null 2>&1 || true
    if [[ -n $tgt_pid ]]; then kill -KILL "$tgt_pid" 2>/dev/null || true; wait "$tgt_pid" 2>/dev/null || true; fi
    rm -rf -- "$work"
}
trap cleanup EXIT

modprobe iscsi_tcp
modprobe sg
modprobe st
tgtd --foreground --control-port "$control" --iscsi "portal=$portal" > "$work/tgtd.log" 2>&1 &
tgt_pid=$!
tgt() { tgtadm --control-port "$control" --lld iscsi "$@"; }
for ((waited=0; waited<40; waited++)); do
    if tgt --mode target --op show >/dev/null 2>&1; then break; fi
    kill -0 "$tgt_pid" || { cat "$work/tgtd.log" >&2; exit 1; }
    sleep .25
done
tgt --mode target --op new --tid 1 --targetname "$target"
tgt --mode target --op bind --tid 1 --initiator-address 127.0.0.1
for label in BBHFIRST BBHLAST; do
    tgtimg --op new --device-type tape --type data --size 256 --barcode "$label" --file "$work/$label"
done
truncate -s 1024 "$work/library"
tgt --mode logicalunit --op new --tid 1 --lun 1 --device-type tape --backing-store "$work/BBHFIRST"
tgt --mode logicalunit --op update --tid 1 --lun 1 --params "vendor_id=BBHYPER,product_id=BBHVTLD,scsi_sn=BBHLTO1,online=0"
tgt --mode logicalunit --op new --tid 1 --lun 2 --device-type changer --backing-store "$work/library"
changer() { tgt --mode logicalunit --op update --tid 1 --lun 2 --params "$1"; }
changer "vendor_id=BBHYPER,product_id=BBHVTLC,scsi_sn=BBHLIB1,media_home=$work"
changer "element_type=4,start_address=1,quantity=1"
changer "element_type=4,address=1,tid=1,lun=1"
changer "element_type=1,start_address=16,quantity=1"
changer "element_type=2,start_address=1024,quantity=2"
changer "element_type=2,address=1024,barcode=BBHFIRST,sides=1"
changer "element_type=2,address=1025,barcode=BBHLAST,sides=1"

iscsiadm -m node -T "$target" -p "$portal" -o new
timeout 35s iscsiadm -m node -T "$target" -p "$portal" --login
udevadm settle --timeout=15
find_fixture() {
    local node base
    for node in "$1"/*; do
        base=${node##*/}
        [[ $base =~ $2 ]] || continue
        if [[ $(tr -d '[:space:]' < "$node/device/model") == "$3" ]]; then
            test -c "/dev/$base"
            printf '/dev/%s\n' "$base"
            return
        fi
    done
    return 1
}
drive=$(find_fixture /sys/class/scsi_tape '^nst[0-9]+$' BBHVTLD)
library=$(find_fixture /sys/class/scsi_generic '^sg[0-9]+$' BBHVTLC)
shopt -s nullglob
found=false
for link in /dev/tape/by-id/* /dev/tape/by-path/*; do
    if [[ $(readlink -f -- "$link") == "$drive" ]]; then found=true; break; fi
done
if [[ $found == false ]]; then
    mkdir -p /dev/tape/by-id
    alias_path="/dev/tape/by-id/bbhyper-vtl-${work##*.}-nst"
    ln -s "$drive" "$alias_path"
fi

mtx -f "$library" status
if ! BBHYPER_TEST_TAPE_DRIVE="$drive" BBHYPER_TEST_TAPE_LIBRARY="$library" \
    strace -f -o "$work/tape.trace" -yy -e trace=read,write,ioctl \
    "$probe" -test.v -test.run '^TestBBHyperVirtualSCSITape$' -test.timeout 4m; then
    awk -v drive="$drive" 'index($0, drive) && / (read|write|ioctl)\(/' "$work/tape.trace" >&2
    timeout -k 2s 5s sg_raw "$drive" 01 00 00 00 00 00 >&2 || true
    timeout -k 2s 5s sg_raw -vv --request=65536 --outfile=/dev/null "$drive" 08 00 01 00 00 00 >&2 || true
    tail -40 "$work/tgtd.log" >&2
    exit 1
fi

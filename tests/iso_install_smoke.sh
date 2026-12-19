#!/bin/bash
set -euo pipefail

image=$(realpath -- "$1")
test -s "$image"
node_role=
if [[ ${BBHYPER_TEST_COMPUTE_ROLE:-0} == 1 ]]; then node_role=compute; fi
if [[ ${BBHYPER_TEST_BACKUP_ROLE:-0} == 1 ]]; then
    test -z "$node_role"
    node_role=backup
fi
if [[ ${BBHYPER_TEST_QUORUM_ROLE:-0} == 1 ]]; then
    test -z "$node_role"
    node_role=quorum
fi
lxc=${BBHYPER_TEST_INSTALLED_LXC:-0}
cache_probe=${2:-}
console_probe=${3:-}
graphical_guest=${4:-}
hotplug_guest=${BBHYPER_TEST_INSTALLED_HOTPLUG_GUEST:-}
if [[ -n $hotplug_guest ]]; then
    test -z "$node_role"
    test -s "$hotplug_guest"
fi
filesystem_guest=${BBHYPER_TEST_INSTALLED_FILESYSTEM_GUEST:-}
filesystem_compute=${BBHYPER_TEST_INSTALLED_FILESYSTEM_COMPUTE:-}
filesystem_agent=${BBHYPER_TEST_INSTALLED_FILESYSTEM_AGENT:-}
snapshot_plans=${BBHYPER_TEST_INSTALLED_SNAPSHOT_PLANS:-0}
snapshot_management=${BBHYPER_TEST_INSTALLED_SNAPSHOT_MANAGEMENT:-}
snapshot_web_driver=${BBHYPER_TEST_INSTALLED_SNAPSHOT_WEB_DRIVER:-}
snapshot_web=${BBHYPER_TEST_INSTALLED_SNAPSHOT_WEB:-}
if [[ $snapshot_plans == 1 ]]; then
    test -n "$filesystem_guest"
    test "${BBHYPER_TEST_INSTALLED_FILESYSTEM_FIRMWARE:-0}" = 1
fi
if [[ -n $snapshot_web_driver ]]; then
    test "$snapshot_plans" = 1
    test -x "$snapshot_web_driver"
fi
tests=$(cd -- "$(dirname -- "$0")" && pwd -P)
source "$tests/boot-media.sh"
work=$(mktemp -d)
pid=
browser_pid=
join_pid=
cleanup() {
    if [[ -n $join_pid ]]; then
        kill "$join_pid" 2>/dev/null || true
        wait "$join_pid" 2>/dev/null || true
    fi
    if [[ -n $browser_pid ]]; then
        kill "$browser_pid" 2>/dev/null || true
        wait "$browser_pid" 2>/dev/null || true
    fi
    if [[ -n $pid ]]; then
        kill "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
    fi
    close_media "$work"
}
trap cleanup EXIT

mount_media "$image" "$work/media"
kernel=$(boot_file "$work/media/install/vmlinuz")
initrd=$(boot_file "$work/media/install/initrd.gz")
cp -- "$initrd" "$work/initrd"

mkdir "$work/overlay"
install -m 0755 "$tests/installer-late-check.sh" "$work/overlay/bbh-ci-install-check"
if [[ -n $node_role ]]; then
    install -m 0755 "$tests/installed-node-role.sh" "$work/overlay/bbh-ci-test"
    printf '%s\n' "$node_role" > "$work/overlay/bbh-ci-role"
else
    install -m 0755 "$tests/installed-appliance.sh" "$work/overlay/bbh-ci-test"
fi
install -m 0755 "$tests/installed-boot-update.sh" "$work/overlay/bbh-ci-boot-update"
install -m 0600 "$tests/installer-preseed.cfg" "$work/overlay/preseed.cfg"
update_files=(etc/bbhyper/version usr/share/bbhyper/web/index.html usr/lib/bbhyper/bbhyper
    usr/lib/bbhyper/bbhyper-agent usr/lib/bbhyper/bbhyper-compute usr/lib/bbhyper/bbhyper-release
    usr/lib/bbhyper/bbhyper-init)
unsquashfs -no-progress -dest "$work/update-fixture" "$work/media/live/filesystem.squashfs" "${update_files[@]}" >/dev/null
installed_version=$(< "$work/update-fixture/etc/bbhyper/version")
installed_version=${installed_version#BBHyper }
IFS=. read -r major minor patch <<< "${installed_version%%[-+]*}"
next_version="$major.$minor.$((patch + 1))"
if [[ $installed_version == *-beta.* ]]; then next_version+=-beta.0
elif [[ $installed_version == *-dev.* ]]; then next_version+=-dev.0
fi
printf 'BBHyper %s\n' "$next_version" > "$work/update-fixture/etc/bbhyper/version"
tar --sort=name --zstd -C "$work/update-fixture" -cf "$work/overlay/bbh-ci-boot-package.tar.zst" .
overlay=(preseed.cfg bbh-ci-install-check bbh-ci-test bbh-ci-boot-update bbh-ci-boot-package.tar.zst bbh-ci-guest.iso bbh-ci-login)
if [[ -n $node_role ]]; then
    overlay+=(bbh-ci-role)
else
    install -m 0755 "$tests/installed-management-recovery.sh" "$work/overlay/bbh-ci-management-recovery"
    overlay+=(bbh-ci-management-recovery)
fi
if [[ $lxc == 1 ]]; then
    test -z "$node_role"
    install -m 0755 "$tests/installed-lxc.sh" "$work/overlay/bbh-ci-lxc"
    install -m 0755 /usr/bin/busybox "$work/overlay/bbh-ci-lxc-busybox"
    overlay+=(bbh-ci-lxc bbh-ci-lxc-busybox)
fi
if [[ $node_role == backup ]]; then
    install -m 0755 "$tests/installed-backup-receiver.sh" "$work/overlay/bbh-ci-backup-receiver"
    overlay+=(bbh-ci-backup-receiver)
fi
if [[ $node_role == quorum ]]; then
    install -m 0755 "$tests/installed-quorum-member.sh" "$work/overlay/bbh-ci-quorum-member"
    overlay+=(bbh-ci-quorum-member)
fi
join_fixture=()
join_kernel=
join_vm=()
if [[ ${BBHYPER_TEST_MANAGED_JOIN_MEDIA:-0} == 1 ]]; then
    hardware=b722461b-eca0-4aeb-88e8-c82e92f84435
    bash "$tests/create-join-media.sh" "$work/join-media" "$installed_version" "$hardware"
    sha256sum "$work/join-media/bbhyper-management-join.json" | cut -d ' ' -f 1 > "$work/overlay/bbh-ci-managed-join-sha"
    install -m 0755 "$tests/installed-managed-join.sh" "$work/overlay/bbh-ci-managed-join"
    overlay+=(bbh-ci-managed-join bbh-ci-managed-join-sha)
    join_vm=(-uuid "$hardware")
    join_fixture=(-drive "file=$work/join-media/profile.raw,if=none,format=raw,id=joinmedia,readonly=on"
        -device virtio-blk-pci,drive=joinmedia,serial=bbh-ci-join-media)
    join_kernel=' bbhyper.join-partuuid=c61dd02f-01'
fi
s3_minio=${BBHYPER_TEST_INSTALLED_S3_MINIO:-}
if [[ -n $s3_minio ]]; then
    install -m 0755 "$s3_minio" "$work/overlay/bbh-ci-s3-minio"
    install -m 0755 "$tests/installed-s3-setup.sh" "$work/overlay/bbh-ci-s3-setup"
    overlay+=(bbh-ci-s3-minio bbh-ci-s3-setup)
fi
offsite_disk_restore=${BBHYPER_TEST_INSTALLED_OFFSITE_DISK_RESTORE:-}
if [[ -n $offsite_disk_restore ]]; then
    install -m 0755 "$offsite_disk_restore" "$work/overlay/bbh-ci-offsite-disk-restore"
    overlay+=(bbh-ci-offsite-disk-restore)
fi
installed_network=()
if [[ -n $snapshot_web_driver ]]; then
    browser_port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
    printf '%s\n' "$browser_port" > "$work/overlay/bbh-ci-snapshot-browser-port"
    overlay+=(bbh-ci-snapshot-browser-port)
    if [[ -n $snapshot_web ]]; then
        install -m 0644 "$snapshot_web" "$work/overlay/bbh-ci-snapshot-web.tar.gz"
        overlay+=(bbh-ci-snapshot-web.tar.gz)
    fi
    installed_network=(-netdev "user,id=snapshot-web,restrict=on,hostfwd=tcp:127.0.0.1:$browser_port-10.0.2.15:443"
        -device virtio-net-pci,netdev=snapshot-web,mac=52:54:00:bb:06:61)
fi
if [[ -z $node_role && -z $filesystem_guest ]]; then
    installed_network+=(-netdev user,id=guest-uplink,restrict=on,net=192.0.2.0/24
        -device virtio-net-pci,netdev=guest-uplink,mac=52:54:00:bb:06:62)
fi
if [[ -n $filesystem_guest ]]; then
    install -m 0755 "$tests/installed-guest-filesystem.sh" "$work/overlay/bbh-ci-test"
    install -m 0644 "$filesystem_guest" "$work/overlay/bbh-ci-filesystem-guest.iso"
    overlay+=(bbh-ci-filesystem-guest.iso)
    if [[ ${BBHYPER_TEST_INSTALLED_FILESYSTEM_FIRMWARE:-0} == 1 ]]; then
        touch "$work/overlay/bbh-ci-filesystem-firmware"
        overlay+=(bbh-ci-filesystem-firmware)
    fi
    if [[ -n $filesystem_compute ]]; then
        install -m 0755 "$filesystem_compute" "$work/overlay/bbh-ci-filesystem-compute"
        overlay+=(bbh-ci-filesystem-compute)
    fi
    if [[ -n $filesystem_agent ]]; then
        install -m 0755 "$filesystem_agent" "$work/overlay/bbh-ci-filesystem-agent"
        install -m 0644 "$tests/../host-os/rootfs/etc/systemd/system/bbh-agent.service" "$work/overlay/bbh-ci-agent.service"
        overlay+=(bbh-ci-filesystem-agent bbh-ci-agent.service)
    fi
    if [[ $snapshot_plans == 1 ]]; then
        install -m 0644 "$tests/installed-snapshot-plans.sh" "$work/overlay/bbh-ci-snapshot-plans"
        overlay+=(bbh-ci-snapshot-plans)
        if [[ -n $snapshot_management ]]; then
            install -m 0755 "$snapshot_management" "$work/overlay/bbh-ci-snapshot-management"
            overlay+=(bbh-ci-snapshot-management)
        fi
    fi
fi
if [[ -n $cache_probe ]]; then
    install -m 0755 -- "$cache_probe" "$work/overlay/bbh-ci-media"
    overlay+=(bbh-ci-media)
fi
if [[ -n $console_probe ]]; then
    install -m 0755 -- "$console_probe" "$work/overlay/bbh-ci-console"
    overlay+=(bbh-ci-console)
fi
if [[ -n $graphical_guest ]]; then
    install -m 0644 -- "$graphical_guest" "$work/overlay/bbh-ci-graphical.iso"
    overlay+=(bbh-ci-graphical.iso)
fi
if [[ -n $hotplug_guest ]]; then
    install -m 0644 -- "$hotplug_guest" "$work/overlay/bbh-ci-hotplug.iso"
    install -m 0644 -- "$tests/installed-hotplug.sh" "$work/overlay/bbh-ci-hotplug"
    overlay+=(bbh-ci-hotplug.iso bbh-ci-hotplug)
fi
mkdir "$work/guest-probe"
as --32 -o "$work/serial-boot.o" "$tests/../compute-engine/testdata/serial-boot.S"
objcopy -O binary -j .text "$work/serial-boot.o" "$work/guest-probe/boot.img"
xorriso -as mkisofs -quiet -o "$work/overlay/bbh-ci-guest.iso" -b boot.img -no-emul-boot -boot-load-size 4 "$work/guest-probe"
# Use exactly eight characters, including values which need care in preseed and JSON.
(umask 077; printf ' %s:x\\\n' "$(openssl rand -hex 2)" > "$work/overlay/bbh-ci-login")
(cd -- "$work/overlay" && printf '%s\n' "${overlay[@]}" | cpio --quiet -o -H newc | gzip -n) >> "$work/initrd"
qemu-img create -f qcow2 "$work/empty-system.qcow2" 14G >/dev/null
mkdir "$work/existing-storage-files"
printf 'BBHyper existing storage preservation check\n' > "$work/existing-storage-files/existing-data"
truncate -s 64M "$work/existing-storage.raw"
mkfs.ext4 -q -F -d "$work/existing-storage-files" -L BBH_EXISTING "$work/existing-storage.raw"
existing_storage_sha=$(sha256sum "$work/existing-storage.raw")

acceleration=tcg
if [[ -r /dev/kvm && -w /dev/kvm ]]; then
    acceleration=kvm
fi
# VirtIO block devices expose at most 20 bytes of each serial to the installer.
common=(-machine q35 -accel "$acceleration" -m 2048 -smp 2 -nic none -vga std -display none -monitor none
    -drive "file=$work/empty-system.qcow2,if=none,format=qcow2,id=systemdisk"
    -device virtio-blk-pci,drive=systemdisk,serial=bbh-ci-install,bootindex=1)
common+=("${join_vm[@]}")
if [[ $acceleration == kvm ]]; then
    common+=(-cpu host)
fi

if ! timeout --foreground 780 qemu-system-x86_64 "${common[@]}" "${join_fixture[@]}" -no-reboot -serial "file:$work/install.log" -cdrom "$image" \
    -drive "file=$work/existing-storage.raw,if=none,format=raw,id=existingstorage" \
    -device virtio-blk-pci,drive=existingstorage,serial=bbh-ci-existing \
    -kernel "$kernel" -initrd "$work/initrd" -append "auto=true priority=critical console=ttyS0,115200$join_kernel"; then
    tail -100 "$work/install.log" >&2
    exit 1
fi
if [[ $(sha256sum "$work/existing-storage.raw") != "$existing_storage_sha" ]]; then
    echo 'The secondary disk changed during BBHyper installation.' >&2
    exit 1
fi
echo 'BBHYPER_EXISTING_STORAGE_PRESERVED'

storage_fixture=()
if [[ -z $node_role && -z $filesystem_guest ]]; then
    # Leave space for the ISO and filesystem above the 256 MiB media reserve.
    truncate -s 1G "$work/local-datastore.raw"
    storage_fixture=(-drive "file=$work/local-datastore.raw,if=none,format=raw,id=localstore"
        -device virtio-blk-pci,drive=localstore,serial=bbh-ci-local)
fi
usb_fixture=()
if [[ $acceleration == kvm && -z $filesystem_guest ]]; then
    truncate -s 256M "$work/backup-usb.raw"
    mkfs.ext4 -q -F -L BBH_CI_USB "$work/backup-usb.raw"
    usb_fixture=(-device qemu-xhci,id=backupusb
        -drive "file=$work/backup-usb.raw,if=none,format=raw,id=backupusbdrive"
        -device usb-storage,bus=backupusb.0,drive=backupusbdrive)
fi
if [[ $node_role == compute && ${BBHYPER_TEST_MANAGED_JOIN_MEDIA:-0} == 1 ]]; then
    # The disposable compute test must run in its own empty net namespace.
    test "$(readlink /proc/self/ns/net)" != "$(readlink /proc/1/ns/net)"
    test "$(ip -o link show | wc -l)" -eq 1
    ip link set lo up
    ip tuntap add dev bbhjoin0 mode tap
    ip address add 192.0.2.46/24 dev bbhjoin0
    ip link set bbhjoin0 up
    installed_network+=(-netdev tap,id=join,ifname=bbhjoin0,script=no,downscript=no
        -device virtio-net-pci,netdev=join,mac=52:54:00:bb:06:63)
    python3 "$tests/installed-join-controller.py" "$work/join-media" &
    join_pid=$!
fi
result_serial=()
role_result="$work/role-results.log"
if [[ -n $node_role ]]; then
    result_serial=(-serial "file:$role_result")
fi
(umask 077; head -c 64 /dev/urandom > "$work/ci-test-keys")
qemu-system-x86_64 "${common[@]}" -fw_cfg "name=opt/bbh-ci/keys,file=$work/ci-test-keys" "${installed_network[@]}" "${storage_fixture[@]}" "${usb_fixture[@]}" -serial "file:$work/installed.log" \
    "${result_serial[@]}" -qmp "unix:$work/installed.qmp,server=on,wait=off" -boot c &
pid=$!
if [[ -n $snapshot_web_driver ]]; then
    "$snapshot_web_driver" "https://127.0.0.1:$browser_port" "$work/overlay/bbh-ci-login" \
        "$tests/installed-snapshot-browser.cjs" > "$work/browser.log" 2>&1 &
    browser_pid=$!
fi
send_console_f2() {
    python3 - "$work/installed.qmp" <<'PYTHON'
import json
import socket
import sys

with socket.socket(socket.AF_UNIX) as monitor:
    monitor.settimeout(5)
    monitor.connect(sys.argv[1])
    with monitor.makefile("rwb") as channel:
        if "QMP" not in json.loads(channel.readline()):
            raise RuntimeError("The installed VM did not send a QMP greeting")
        for request in (
            {"execute": "qmp_capabilities", "id": "enable"},
            {"execute": "send-key", "arguments": {"keys": [{"type": "qcode", "data": "f2"}]}, "id": "language"},
        ):
            channel.write(json.dumps(request).encode() + b"\n")
            channel.flush()
            while True:
                reply = json.loads(channel.readline())
                if reply.get("id") != request["id"]:
                    continue
                if "return" not in reply:
                    raise RuntimeError(f"QMP rejected the installed console test: {reply}")
                break
PYTHON
}
first_f2_sent=false
second_f2_sent=false
# Includes the graphical guest, ordered guest boots after restart, and a signed update reboot.
installed_timeout=990
if [[ -n $hotplug_guest ]]; then installed_timeout=1350; fi
installed_wait_started=$SECONDS
host_reboot_wait=false
update_reboot_wait=false
while (( SECONDS - installed_wait_started < installed_timeout )); do
    waited=$((SECONDS - installed_wait_started))
    if [[ -z $node_role && $host_reboot_wait == false ]] &&
            grep -Fq 'BBHYPER_HOST_RESTART_QUEUED' "$work/installed.log" 2>/dev/null; then
        # The guest checks alone have a 240-second window after this reboot.
        if (( waited + 420 > installed_timeout )); then installed_timeout=$((waited + 420)); fi
        host_reboot_wait=true
    fi
    if [[ -z $node_role && $update_reboot_wait == false ]] &&
            grep -Fq 'BBHYPER_HOST_RESTART_RECONCILED' "$work/installed.log" 2>/dev/null; then
        if (( waited + 240 > installed_timeout )); then installed_timeout=$((waited + 240)); fi
        update_reboot_wait=true
    fi
    if [[ -n $node_role ]] && grep -Fq "BBHYPER_${node_role^^}_ROLE_REBOOT_OK" "$role_result" 2>/dev/null; then
        grep -F "BBHYPER_INSTALLED_ZFS_HOST_ID $node_role " "$role_result"
        if [[ $node_role == compute ]]; then
            grep -F 'BBHYPER_INSTALLED_OPENZFS_MIRROR_CREATED' "$role_result"
            grep -F 'BBHYPER_INSTALLED_OPENZFS_MIRROR_REIMPORTED' "$role_result"
            if [[ -n $join_pid ]]; then
                grep -F 'BBHYPER_COMPUTE_MEDIA_ENROLLMENT_OK' "$role_result"
                wait "$join_pid"
                join_pid=
                test -f "$work/join-media/confirmed"
            fi
        fi
        grep -F "BBHYPER_${node_role^^}_ROLE_FIRST_BOOT_OK" "$role_result"
        grep -F "BBHYPER_${node_role^^}_ROLE_REBOOT_OK" "$role_result"
        if [[ $node_role == quorum ]]; then
            grep -F 'BBHYPER_QUORUM_ROLE_MAJORITY_OK' "$role_result"
            grep -F 'BBHYPER_QUORUM_ROLE_STORED_VOTE_OK' "$role_result"
        fi
        exit 0
    fi
    if [[ -n $node_role ]] && grep -Fq 'BBHYPER_INSTALLED_SMOKE_FAILED' "$role_result" 2>/dev/null; then
        break
    fi
    if [[ -n $browser_pid ]] && ! kill -0 "$browser_pid" 2>/dev/null; then
        if ! wait "$browser_pid" || ! grep -Fx BBHYPER_INSTALLED_SNAPSHOT_BROWSER_OK "$work/browser.log"; then
            tail -35 "$work/browser.log" >&2
            break
        fi
        browser_pid=
    fi
    if [[ $snapshot_plans == 1 && -z $browser_pid ]] && grep -Fq 'BBHYPER_INSTALLED_SNAPSHOT_PLAN_RESTORE_OK' "$work/installed.log" 2>/dev/null; then
        grep -F BBHYPER_INSTALLED_SNAPSHOT_PLAN_INTERVALS_OK "$work/installed.log"
        grep -F BBHYPER_INSTALLED_SNAPSHOT_PLAN_RETENTION_OK "$work/installed.log"
        grep -F BBHYPER_INSTALLED_SNAPSHOT_IN_PLACE_OK "$work/installed.log"
        grep -F BBHYPER_INSTALLED_SNAPSHOT_PLAN_RESTORE_OK "$work/installed.log"
        exit 0
    fi
    if [[ -n $filesystem_guest ]] && grep -Fq 'BBHYPER_INSTALLED_FILESYSTEM_RESTORE_OK' "$work/installed.log" 2>/dev/null; then
        grep -F BBHYPER_INSTALLED_FILESYSTEM_AGENT_OK "$work/installed.log"
        grep -F BBHYPER_INSTALLED_FILESYSTEM_ROTATION_OK "$work/installed.log"
        grep -F BBHYPER_INSTALLED_FILESYSTEM_SNAPSHOT_OK "$work/installed.log"
        grep -F BBHYPER_INSTALLED_FILESYSTEM_CATALOG_OK "$work/installed.log"
        if [[ ${BBHYPER_TEST_INSTALLED_FILESYSTEM_FIRMWARE:-0} == 1 ]]; then
            grep -F BBHYPER_INSTALLED_FILESYSTEM_FIRMWARE_OK "$work/installed.log"
        fi
        grep -F BBHYPER_INSTALLED_FILESYSTEM_MANAGED_RESTORE_OK "$work/installed.log"
        grep -F BBHYPER_INSTALLED_FILESYSTEM_AGENT_RESTORE_OK "$work/installed.log"
        grep -F BBHYPER_INSTALLED_FILESYSTEM_RESTORE_OK "$work/installed.log"
        exit 0
    fi
    if [[ -n $filesystem_guest ]] && grep -Fq 'BBHYPER_INSTALLED_FILESYSTEM_FAILED' "$work/installed.log" 2>/dev/null; then
        break
    fi
    if [[ $first_f2_sent == false ]] && grep -Fq 'BBHYPER_LOCAL_GUI_F2_FIRST' "$work/installed.log" 2>/dev/null; then
        send_console_f2
        first_f2_sent=true
    fi
    if [[ $second_f2_sent == false ]] && grep -Fq 'BBHYPER_LOCAL_GUI_F2_SECOND' "$work/installed.log" 2>/dev/null; then
        send_console_f2
        second_f2_sent=true
    fi
    if grep -Fq 'BBHYPER_INSTALLED_SMOKE_OK' "$work/installed.log" 2>/dev/null; then
        if [[ ${BBHYPER_TEST_MANAGED_JOIN_MEDIA:-0} == 1 ]]; then
            grep -F 'BBHYPER_INSTALLED_MANAGED_JOIN_OK' "$work/installed.log"
            grep -F 'BBHYPER_INSTALLED_MANAGED_PAIRING_OK' "$work/installed.log"
        fi
        echo "BBHyper was installed and the installed appliance passed HTTPS, local enrollment, VM creation and restart checks."
        if [[ -n $s3_minio ]]; then
            grep -F 'BBHYPER_INSTALLED_S3_SETUP_OK' "$work/installed.log"
            if [[ $acceleration == kvm ]]; then
                grep -F 'BBHYPER_INSTALLED_S3_OBJECT_LOCK_OK' "$work/installed.log"
            fi
        fi
        if [[ -n $offsite_disk_restore ]]; then
            grep -F 'BBHYPER_INSTALLED_OFFSITE_DISK_RESTORE_OK' "$work/installed.log"
            grep -F 'BBHYPER_INSTALLED_OFFSITE_FILE_RECOVERY_OK' "$work/installed.log"
            grep -F 'BBHYPER_INSTALLED_OFFSITE_VM_RESTORE_OK' "$work/installed.log"
        fi
        if [[ $lxc == 1 ]]; then
            grep -F 'BBHYPER_INSTALLED_LXC_OK' "$work/installed.log"
        fi
        grep -F 'BBHYPER_INSTALLED_LOCAL_REPOSITORY_OK' "$work/installed.log"
        grep -F 'BBHYPER_INSTALLED_NATIVE_BACKUP_NODE_OK' "$work/installed.log"
        grep -F 'BBHYPER_INSTALLED_NATIVE_METADATA_OK' "$work/installed.log"
        grep -F 'BBHYPER_INSTALLED_MANAGEMENT_RECOVERY_OK' "$work/installed.log"
        if [[ $acceleration == kvm ]]; then
            grep -F 'BBHYPER_INSTALLED_LOCAL_REPOSITORY_VERIFY_OK' "$work/installed.log"
            grep -F 'BBHYPER_LOCAL_PROXY_CONTROLLER_RECONNECT_OK' "$work/installed.log"
            grep -F 'BBHYPER_INSTALLED_NATIVE_BACKUP_RECOVERY_OK' "$work/installed.log"
        fi
        if (( ${#usb_fixture[@]} != 0 )); then
            grep -F 'BBHYPER_INSTALLED_EXTERNAL_BACKUP_DRIVE_OK' "$work/installed.log"
        fi
        if [[ -n $hotplug_guest ]]; then
            grep -F 'BBHYPER_INSTALLED_VM_HOTPLUG_OK' "$work/installed.log"
        fi
        grep -F 'BBHYPER_VM_JOB_OK' "$work/installed.log"
        grep -F 'BBHYPER_CATALOG_VM_OK' "$work/installed.log"
        grep -F 'BBHYPER_PORT_GROUP_LIFECYCLE_API_OK' "$work/installed.log"
        grep -F 'BBHYPER_INSTALLED_GUEST_INTERNET_READY' "$work/installed.log"
        grep -F 'BBHYPER_GUEST_UPLINK_RESTORED_ON_AGENT_START' "$work/installed.log"
        grep -F 'BBHYPER_GUEST_UPLINK_API_OK' "$work/installed.log"
        grep -F 'BBHYPER_GUEST_LAN_ROUTER_DHCP_OK' "$work/installed.log"
        grep -F 'BBHYPER_VXLAN_AGENT_API_OK' "$work/installed.log"
        grep -F 'BBHYPER_FINISH_INSTALLATION_OK' "$work/installed.log"
        grep -F 'BBHYPER_HOST_SSH_ACCESS_OK' "$work/installed.log"
        if (( ${#storage_fixture[@]} != 0 )); then
            grep -F 'BBHYPER_LOCAL_DATASTORE_OK' "$work/installed.log"
        fi
        grep -F 'BBHYPER_HOST_RESTART_GUEST_GUARD_OK' "$work/installed.log"
        grep -F 'BBHYPER_SUPPORT_BUNDLE_OK' "$work/installed.log"
        grep -F 'BBHYPER_JOB_HISTORY_REATTACHED_OK' "$work/installed.log"
        grep -F 'BBHYPER_HOST_RESTART_RECONCILED' "$work/installed.log"
        if [[ $acceleration == kvm ]]; then
            grep -F 'BBHYPER_VM_AUTOSTART_REBOOT_OK' "$work/installed.log"
        fi
        grep -F 'BBHYPER_BOOT_UPDATE_WITHOUT_DBUS_OK' "$work/installed.log"
        grep -F 'BBHYPER_BOOT_MENU_UPDATED_BEFORE_RESTART' "$work/installed.log"
        grep -F 'BBHYPER_INSTALLED_GATEWAY_READY' "$work/installed.log"
        grep -F 'BBHYPER_INSTALLED_GATEWAY_LEGACY_LAYOUT' "$work/installed.log"
        grep -F 'BBHYPER_INSTALLED_GATEWAY_RESTORED_AFTER_UPDATE' "$work/installed.log"
        grep -F 'BBHYPER_INSTALLED_TLS_AND_UPDATE_CLEANUP_OK' "$work/installed.log"
        grep -F 'BBHYPER_FIRST_ADMIN_OK' "$work/installed.log"
        grep -F 'BBHYPER_LOCAL_GUI_OK' "$work/installed.log"
        grep -F 'BBHYPER_LOCAL_GUI_LANGUAGE_OK' "$work/installed.log"
        if [[ $acceleration == kvm ]]; then
            grep -F 'BBHYPER_CATALOG_VM_SOFTWARE_BOOT_OK' "$work/installed.log"
            grep -F 'BBHYPER_PORT_MIRROR_MANAGEMENT_OK' "$work/installed.log"
        fi
        if [[ -n $console_probe ]]; then
            grep -F 'BBHYPER_METRIC_HISTORY_OK' "$work/installed.log"
            grep -F 'BBHYPER_HOST_ROOT_CONSOLE_OK' "$work/installed.log"
        fi
        if [[ -n $console_probe && $acceleration == kvm ]]; then
            grep -F 'BBHYPER_SERIAL_CONSOLE_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_CRASH_ALERT_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_POWER_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_BACKUP_TRACKING_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_INCREMENTAL_BACKUP_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_BACKUP_TRACKING_RESET_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_EDIT_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_DISK_RESIZE_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_DISK_LIMITS_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_THIN_STORAGE_OK' "$work/installed.log"
            grep -F 'BBHYPER_EXTERNAL_ISO_LIBRARY_OK' "$work/installed.log"
            grep -F 'BBHYPER_SEALED_REBOOT_OK' "$work/installed.log"
            grep -F 'BBHYPER_SELF_SERVICE_BOOT_DELETE_OK' "$work/installed.log"
            grep -F 'BBHYPER_PERMANENT_ISO_UPLOAD_OK' "$work/installed.log"
            grep -F 'BBHYPER_VM_DELETE_OK' "$work/installed.log"
            grep -F 'BBHYPER_INSTALLED_RECOVERY_DISK_ANALYSIS_OK' "$work/installed.log"
            grep -F 'BBHYPER_INSTALLED_RECOVERY_PARTITION_ANALYSIS_OK' "$work/installed.log"
            grep -F 'BBHYPER_INSTALLED_RECOVERY_FILE_BROWSER_OK' "$work/installed.log"
            grep -F 'BBHYPER_INSTALLED_RECOVERY_FILE_DOWNLOAD_OK' "$work/installed.log"
            grep -F 'BBHYPER_INSTALLED_BACKUP_POINT_FILE_DOWNLOAD_OK' "$work/installed.log"
            grep -F 'BBHYPER_INSTALLED_BACKUP_DATA_DISK_FILE_DOWNLOAD_OK' "$work/installed.log"
            grep -F 'BBHYPER_INSTALLED_BACKUP_DISK_RESTORE_OK' "$work/installed.log"
            grep -F 'BBHYPER_INSTALLED_BACKUP_DISK_RESTORE_TO_STORAGE_OK' "$work/installed.log"
            grep -F 'BBHYPER_INSTALLED_RECOVERY_DISK_IMPORT_OK' "$work/installed.log"
            if [[ -n $graphical_guest ]]; then
                grep -F 'BBHYPER_GRAPHICAL_CONSOLE_OK' "$work/installed.log"
                grep -F 'BBHYPER_VM_GRACEFUL_SHUTDOWN_OK' "$work/installed.log"
                grep -F 'BBHYPER_VM_DEPENDENCY_ORDER_OK' "$work/installed.log"
                if [[ -n $cache_probe && -n ${storage_fixture[*]} ]]; then
                    grep -F 'BBHYPER_SELECTED_ISO_SOURCES_OK' "$work/installed.log"
                fi
            fi
        fi
        if [[ -n $cache_probe ]]; then
            grep -F 'BBHYPER_ISO_CACHE_CLEANUP_OK' "$work/installed.log"
            grep -F 'BBHYPER_ISO_CACHE_PIN_OK' "$work/installed.log"
        fi
        exit 0
    fi
    if grep -Fq 'BBHYPER_INSTALLED_SMOKE_FAILED' "$work/installed.log" 2>/dev/null; then
        break
    fi
    if ! kill -0 "$pid" 2>/dev/null; then
        break
    fi
    sleep 2
done
if (( SECONDS - installed_wait_started >= installed_timeout )); then
    printf 'Installed appliance timed out after %s seconds while waiting for the smoke checks.\n' "$installed_timeout" >&2
fi
if [[ -n $node_role && -f $role_result ]]; then
    tail -120 "$role_result" >&2
fi
tail -120 "$work/installed.log" | sed '/BBHYPER_GRAPHICAL_TEST:/d' >&2
grep -E 'bbh-ci-test.*BBHYPER_[A-Z0-9_]+_(OK|READY|RECONCILED|FAILED)' "$work/installed.log" | tail -80 >&2 || true
grep -F 'BBHYPER_GRAPHICAL_TEST:' "$work/installed.log" >&2 || true
exit 1

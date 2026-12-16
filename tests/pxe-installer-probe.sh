#!/bin/bash
set -Eeuo pipefail
trap 'printf "PXE probe failed at line %s\n" "$LINENO" >&2' ERR

work=$1
firmware=${2:-direct}
test_phase=${3:-media}
case "$firmware" in direct|bios|uefi) ;; *) exit 2 ;; esac
case "$test_phase" in media|install) ;; *) exit 2 ;; esac
project=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
port=49183
release="$work/release"
key="$project/security/release-trust/bbh-development-dev162-ed25519.pem"
release_tool=${BBHYPER_RELEASE_TOOL:-bbhyper-release}
tag=${BBHYPER_TEST_PXE_TAG:-}
if [[ ! $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+-dev\.[0-9]+$ ]]; then
    printf 'Set BBHYPER_TEST_PXE_TAG to a published BBHyper development release.\n' >&2
    exit 2
fi
# Keep older published media tied to the original development key.
if [[ $tag == v0.1.0-dev.* ]] && (( 10#${tag##*.} < 162 )); then
    key="$project/security/release-trust/bbh-development-ed25519.pem"
fi
mkdir -p "$work/overlay"
access=()
if [[ -n ${BBHYPER_TEST_PXE_TOKEN_FILE:-} ]]; then
    access=(--token-file "$BBHYPER_TEST_PXE_TOKEN_FILE")
fi
"$release_tool" fetch-iso --repository skovhuus1/BBhyper --tag "$tag" --output "$release" --public-key "$key" "${access[@]}"
for file in release-manifest.json release-manifest.sig; do
    curl --fail --location --retry 3 --silent --show-error \
        "https://github.com/skovhuus1/BBhyper/releases/download/$tag/$file" -o "$release/$file"
done
expected=$(sha256sum -- "$release/BBHyper-amd64.iso")
expected=${expected%% *}
bash "$project/packaging/prepare-pxe.sh" "$release" "$key" "http://10.0.2.2:$port" "$work/pxe"
cache="$work/pxe/http"
loader="$cache/install"
configs=("$work/pxe/tftp/boot/grub/grub.cfg" "$work/pxe/tftp/boot/grub/"*/grub.cfg)
sed -i -e 's/^set default=0$/set default=1/' -e 's/^set timeout=8$/set timeout=1/' "${configs[@]}"
if [[ $test_phase == install ]]; then
    test "$firmware" != direct
    tests=$(cd -- "$(dirname -- "$0")" && pwd -P)
    install -d "$work/overlay/usr/lib/debian-installer.d"
    cat > "$work/overlay/usr/lib/debian-installer.d/S66bbh-pxe-ci-log" <<'EOF'
if [ -c /dev/ttyS1 ] && [ -f /var/log/syslog ]; then
    tail -n +1 -f /var/log/syslog </dev/null >/dev/ttyS1 2>&1 &
fi
EOF
    sed 's@/bbh-ci-install-check@/bbh-pxe-install-check@' "$tests/installer-preseed.cfg" > "$work/overlay/preseed.cfg"
    printf 'BBHyper %s\n' "${tag#v}" > "$work/overlay/bbh-pxe-version"
    install -m 0755 "$tests/installed-managed-join.sh" "$work/overlay/bbh-pxe-join"
    cat > "$work/overlay/bbh-pxe-install-check" <<'EOF'
#!/bin/sh
set -eu
test "$(cat /target/etc/bbhyper/version)" = "$(cat /bbh-pxe-version)"
test -x /target/usr/lib/bbhyper/bbhyper-compute
cp /bbh-pxe-version /target/usr/lib/bbhyper/bbh-pxe-version
cp /bbh-pxe-join /target/usr/lib/bbhyper/bbh-pxe-join
cat > /target/usr/lib/bbhyper/bbh-pxe-ci-boot <<'CHECK'
#!/bin/sh
set -eu
test "$(cat /etc/bbhyper/version)" = "$(cat /usr/lib/bbhyper/bbh-pxe-version)"
systemctl is-active --quiet bbh-web.service
/bin/bash /usr/lib/bbhyper/bbh-pxe-join --pxe
printf 'BBHYPER_PXE_DISK_BOOT_READY\n'
systemctl --no-block poweroff
CHECK
chmod +x /target/usr/lib/bbhyper/bbh-pxe-ci-boot
cat > /target/etc/systemd/system/bbh-pxe-ci.service <<'UNIT'
[Unit]
Description=BBHyper isolated PXE installation proof
FailureAction=poweroff
Requires=bbh-web.service
After=bbh-web.service bbh-agent.service bbh-managed-join.timer

[Service]
Type=oneshot
ExecStart=/usr/lib/bbhyper/bbh-pxe-ci-boot
StandardOutput=journal+console
StandardError=journal+console
UNIT
mkdir -p /target/etc/systemd/system/multi-user.target.wants
ln -s ../bbh-pxe-ci.service /target/etc/systemd/system/multi-user.target.wants/bbh-pxe-ci.service
printf 'BBHYPER_PXE_INSTALL_WRITTEN\n' >/dev/ttyS0
EOF
fi
if [[ $test_phase == install ]]; then
    (cd "$work/overlay"; find . -mindepth 1 -print0 | cpio --quiet --null -o -H newc | gzip -n -1) >> "$loader/initrd.gz"
    sed -i 's/bbhyper.guided=1/auto=true priority=critical/' "${configs[@]}"
fi
qemu-img create -f qcow2 "$work/blank.qcow2" 18G >/dev/null

arguments="console=ttyS0,115200 bbhyper.pxe-url=http://10.0.2.2:$port/BBHyper-amd64.iso bbhyper.pxe-sha256=$expected bbhyper.guided=1 --- quiet"
bootfile=
case "$firmware" in
    bios) bootfile=boot/grub/i386-pc/core.0 ;;
    uefi) bootfile=boot/grub/x86_64-efi/core.efi ;;
esac

cat > "$work/run-isolated.sh" <<'EOF'
#!/bin/bash
set -euo pipefail
work=$1
expected=$2
cache=$3
firmware=$4
bootfile=$5
arguments=$6
port=$7
test_phase=$8
ip link set lo up
python3 -m http.server "$port" --bind 127.0.0.1 --directory "$cache" > "$work/http.log" 2>&1 &
server=$!
guest=
cleanup() {
    if [[ -n $guest ]]; then kill "$guest" 2>/dev/null || true; wait "$guest" 2>/dev/null || true; fi
    kill "$server" 2>/dev/null || true
    wait "$server" 2>/dev/null || true
}
trap cleanup EXIT
network=user,id=network
boot=()
boot_firmware=()
case "$firmware" in
    direct)
        boot=(-kernel "$cache/install/vmlinuz" -initrd "$cache/install/initrd.gz" -append "$arguments")
        ;;
    bios|uefi)
        network+=",tftp=$work/pxe/tftp,bootfile=$bootfile"
        boot=(-boot order=n,strict=on)
        if [[ $firmware == uefi ]]; then
            cp -- /usr/share/OVMF/OVMF_VARS_4M.fd "$work/efi-vars.fd"
            boot_firmware=(-drive if=pflash,readonly=on,format=raw,file=/usr/share/OVMF/OVMF_CODE_4M.fd
                -drive "if=pflash,format=raw,file=$work/efi-vars.fd")
        fi
        ;;
esac
guest_arguments=(-machine q35,accel=kvm:tcg -uuid "$(cat /proc/sys/kernel/random/uuid)" -m 3584 -smp 2 -display none -monitor none -no-reboot
    -drive "file=$work/blank.qcow2,format=qcow2,if=none,id=install"
    -device virtio-blk-pci,drive=install,serial=bbh-ci-install "${boot_firmware[@]}")
qemu-system-x86_64 "${guest_arguments[@]}" -serial "file:$work/serial.log" -serial "file:$work/installer-syslog.log" \
    -netdev "$network" -device virtio-net-pci,netdev=network "${boot[@]}" \
    > "$work/qemu.log" 2>&1 &
guest=$!
deadline=$((SECONDS + 180))
if [[ $test_phase == install ]]; then deadline=$((SECONDS + 570)); fi
while ((SECONDS < deadline)); do
    if ! kill -0 "$server" 2>/dev/null; then break; fi
    if [[ $test_phase == media ]] && grep -Fq 'BBHYPER_PXE_INSTALLER_MEDIA_READY' "$work/serial.log" 2>/dev/null; then
        grep -F 'BBHYPER_PXE_INSTALLER_MEDIA_READY' "$work/serial.log"
        grep -F 'GET /BBHyper-amd64.iso HTTP/' "$work/http.log"
        printf 'BBHYPER_PXE_BOOT_VERIFIED %s %s\n' "$firmware" "$expected"
        exit 0
    fi
    if ! kill -0 "$guest" 2>/dev/null ||
        grep -Eq 'BBHYPER_PXE_INSTALLER_MEDIA_FAILED|Kernel panic|apt configuration problem' "$work/serial.log" 2>/dev/null; then break; fi
    sleep 1
done
if [[ $test_phase == install ]] && ! kill -0 "$guest" 2>/dev/null &&
    wait "$guest" && grep -Fq 'BBHYPER_PXE_INSTALL_WRITTEN' "$work/serial.log" &&
    grep -Fq 'BBHYPER_PXE_INSTALLER_MEDIA_READY' "$work/serial.log"; then
    guest=
    if timeout 230 qemu-system-x86_64 "${guest_arguments[@]}" -serial "file:$work/disk.log" -nic none \
        -boot order=c,strict=on >> "$work/qemu.log" 2>&1 &&
        grep -Fq 'BBHYPER_INSTALLED_MANAGED_PAIRING_OK' "$work/disk.log" &&
        grep -Fq 'BBHYPER_INSTALLED_MANAGED_JOIN_OK' "$work/disk.log" &&
        grep -Fq 'BBHYPER_PXE_DISK_BOOT_READY' "$work/disk.log"; then
        printf 'BBHYPER_PXE_INSTALLED_AND_BOOTED %s %s\n' "$firmware" "$expected"
        exit 0
    fi
    tail -c 10000 "$work/disk.log" || true
fi
tail -c 10000 "$work/serial.log" || true
tail -80 "$work/installer-syslog.log" || true
cat "$work/qemu.log" "$work/http.log"
exit 1
EOF
unshare --net bash "$work/run-isolated.sh" "$work" "$expected" "$cache" "$firmware" "$bootfile" "$arguments" "$port" "$test_phase"

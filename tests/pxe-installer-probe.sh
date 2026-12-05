#!/bin/bash
set -Eeuo pipefail
trap 'printf "PXE probe failed at line %s\n" "$LINENO" >&2' ERR

work=$1
firmware=${2:-direct}
case "$firmware" in direct|bios|uefi) ;; *) exit 2 ;; esac
cache="$work/cache"
mkdir -p "$cache"
iso="$cache/BBHyper-amd64.iso"
expected=300d760ef31eaa14eb2f5736f3f6e4cd6112313f2f8f78d75862e7330eaef61e
if [[ ! -s "$iso" ]] || ! printf '%s  %s\n' "$expected" "$iso" | sha256sum --status -c; then
    curl --fail --location --retry 3 --silent --show-error \
        https://github.com/skovhuus1/BBhyper/releases/download/v0.1.0-dev.122/BBHyper-amd64.iso -o "$iso.download"
    printf '%s  %s\n' "$expected" "$iso.download" | sha256sum -c
    mv -T -- "$iso.download" "$iso"
fi
available=$(awk '/^MemAvailable:/ {print $2}' /proc/meminfo)
printf 'Build host available memory %s KiB\n' "$available"
test "$available" -ge 4200000

install -d "$work"/{loader,root,packages,overlay}
xorriso -osirrox on -indev "$iso" \
    -extract /install/vmlinuz "$work/loader/vmlinuz" \
    -extract /install/initrd.gz "$work/loader/install.gz" 2>"$work/iso.log"
(cd "$work/root"; gzip -dc "$work/loader/install.gz" | cpio --quiet -idm --no-absolute-filenames)
modules=("$work"/root/usr/lib/modules/*)
[[ "${#modules[@]}" == 1 && -d "${modules[0]}" ]]
kernel=${modules[0]##*/}
xorriso -indev "$iso" -find /pool-udeb -type f -exec echo -- 2>"$work/iso.log" > "$work/package-list"
for kind in nic-modules loop-modules; do
    matches=()
    while IFS= read -r entry; do
        entry=${entry#\'}
        entry=${entry%\'}
        if [[ $entry == /pool-udeb/* && ${entry##*/} == "$kind-$kernel-di_"*.udeb ]]; then
            matches+=("$entry")
        fi
    done < "$work/package-list"
    if [[ ${#matches[@]} != 1 ]]; then
        printf 'Expected one %s package for %s and found %s\n' "$kind" "$kernel" "${#matches[@]}" >&2
        grep -F "/$kind-" "$work/package-list" >&2 || true
        exit 1
    fi
    entry=${matches[0]}
    xorriso -osirrox on -indev "$iso" -extract "$entry" "$work/packages/$kind.udeb" 2>"$work/iso.log"
    dpkg-deb -x "$work/packages/$kind.udeb" "$work/packages/$kind"
    extracted="$work/packages/$kind/usr/lib/modules/$kernel"
    if [[ ! -d $extracted ]]; then extracted="$work/packages/$kind/lib/modules/$kernel"; fi
    test -d "$extracted/kernel"
    install -d "$work/overlay/usr/lib/modules/$kernel"
    cp -a -- "$extracted/kernel" "$work/overlay/usr/lib/modules/$kernel/"
    cp -a -- "$extracted/kernel" "${modules[0]}/"
done
depmod -b "$work/root" "$kernel"
cp -- "${modules[0]}"/modules.{alias,alias.bin,dep,dep.bin,symbols,symbols.bin} "$work/overlay/usr/lib/modules/$kernel/"
printf 'Prepared installer module set for %s\n' "$kernel"

install -d "$work/overlay/usr/lib/"{bbhyper-installer,debian-installer.d}
busybox=$(command -v busybox)
applets=$("$busybox" --list)
for applet in ifconfig losetup mount seq sha256sum sleep udhcpc wget; do grep -Fxq "$applet" <<< "$applets"; done
install -Dm0755 "$busybox" "$work/overlay/usr/lib/bbhyper-installer/pxe-tools/busybox"
cat > "$work/overlay/usr/lib/bbhyper-installer/pxe-lease" <<'EOF'
#!/bin/sh
set -eu
case "$1" in
    bound|renew)
        /usr/lib/bbhyper-installer/pxe-tools/busybox ifconfig "$interface" "$ip" netmask "$subnet" up
        ;;
esac
EOF
cat > "$work/overlay/usr/lib/bbhyper-installer/pxe-media" <<'EOF'
#!/bin/sh
set -eu
[ "$#" -eq 2 ]
url=$1
expected=$2
tools=/usr/lib/bbhyper-installer/pxe-tools/busybox
modprobe virtio_net
modprobe loop
modprobe isofs
nic=
for attempt in $("$tools" seq 1 50); do
    for path in /sys/class/net/*; do
        name=${path##*/}
        if [ "$name" != lo ]; then nic=$name; break; fi
    done
    [ -z "$nic" ] || break
    "$tools" sleep 0.1
done
[ -n "$nic" ]
"$tools" ifconfig "$nic" up
"$tools" udhcpc -q -n -t 6 -T 2 -i "$nic" -s /usr/lib/bbhyper-installer/pxe-lease
install_dir=/bbhyper-pxe
mkdir -p "$install_dir" /cdrom
"$tools" wget -q -O "$install_dir/BBHyper-amd64.iso" "$url"
printf '%s  %s\n' "$expected" "$install_dir/BBHyper-amd64.iso" | "$tools" sha256sum -c
loop=$("$tools" losetup -f)
"$tools" losetup -r "$loop" "$install_dir/BBHyper-amd64.iso"
"$tools" mount -t iso9660 -o ro "$loop" /cdrom
test -s /cdrom/live/filesystem.squashfs
printf 'BBHYPER_PXE_INSTALLER_MEDIA_READY\n' >&2
EOF
chmod +x "$work/overlay/usr/lib/bbhyper-installer"/pxe-{lease,media}
cat > "$work/overlay/usr/lib/debian-installer.d/S67bbhyper-pxe" <<'EOF'
case " $(cat /proc/cmdline) " in
    *" bbhyper.pxe-probe=1 "*)
        pxe_url=
        pxe_sha=
        for arg in $(cat /proc/cmdline); do
            case "$arg" in
                bbhyper.pxe-url=*) pxe_url=${arg#*=} ;;
                bbhyper.pxe-sha256=*) pxe_sha=${arg#*=} ;;
            esac
        done
        /usr/lib/bbhyper-installer/pxe-media "$pxe_url" "$pxe_sha" </dev/null >/dev/ttyS0 2>&1 || {
            printf 'BBHYPER_PXE_INSTALLER_MEDIA_FAILED\n' >/dev/ttyS0
            exit 1
        }
        ;;
esac
EOF
cp -- "$work/loader/install.gz" "$work/loader/pxe.gz"
(cd "$work/overlay"; find usr -print0 | cpio --quiet --null -o -H newc | gzip -n -1) >> "$work/loader/pxe.gz"
qemu-img create -f qcow2 "$work/blank.qcow2" 18G >/dev/null

port=49183
arguments="console=ttyS0,115200 bbhyper.pxe-probe=1 bbhyper.pxe-url=http://10.0.2.2:$port/BBHyper-amd64.iso bbhyper.pxe-sha256=$expected bbhyper.guided=1 --- quiet"
bootfile=
if [[ $firmware != direct ]]; then
    install -d "$work/tftp"
    case "$firmware" in
        bios) platform=i386-pc; bootfile=boot/grub/i386-pc/core.0 ;;
        uefi) platform=x86_64-efi; bootfile=boot/grub/x86_64-efi/core.efi ;;
    esac
    grub-mknetdir --directory="/usr/lib/grub/$platform" --net-directory="$work/tftp" --subdir=/boot/grub
    test -s "$work/tftp/$bootfile"
    ln -s "$work/loader" "$cache/boot"
    cat > "$work/tftp/boot/grub/grub.cfg" <<EOF
set default=0
set timeout=1
insmod http
insmod linux
menuentry 'Install BBHyper' {
    linux (http,10.0.2.2:$port)/boot/vmlinuz $arguments
    initrd (http,10.0.2.2:$port)/boot/pxe.gz
}
EOF
    cp -- "$work/tftp/boot/grub/grub.cfg" "$work/tftp/boot/grub/$platform/grub.cfg"
fi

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
case "$firmware" in
    direct)
        boot=(-kernel "$work/loader/vmlinuz" -initrd "$work/loader/pxe.gz" -append "$arguments")
        ;;
    bios|uefi)
        network+=",tftp=$work/tftp,bootfile=$bootfile"
        boot=(-boot order=n,strict=on)
        if [[ $firmware == uefi ]]; then
            cp -- /usr/share/OVMF/OVMF_VARS_4M.fd "$work/loader/efi-vars.fd"
            boot+=(-drive if=pflash,readonly=on,format=raw,file=/usr/share/OVMF/OVMF_CODE_4M.fd
                -drive "if=pflash,format=raw,file=$work/loader/efi-vars.fd")
        fi
        ;;
esac
qemu-system-x86_64 -machine q35,accel=kvm:tcg -m 3584 -smp 2 -display none -monitor none -no-reboot \
    -serial "file:$work/serial.log" -drive "file=$work/blank.qcow2,if=virtio" \
    -netdev "$network" -device virtio-net-pci,netdev=network "${boot[@]}" \
    > "$work/qemu.log" 2>&1 &
guest=$!
deadline=$((SECONDS + 180))
while ((SECONDS < deadline)); do
    if ! kill -0 "$server" 2>/dev/null; then break; fi
    if grep -Fq 'BBHYPER_PXE_INSTALLER_MEDIA_READY' "$work/serial.log" 2>/dev/null; then
        grep -F 'BBHYPER_PXE_INSTALLER_MEDIA_READY' "$work/serial.log"
        grep -F 'GET /BBHyper-amd64.iso HTTP/' "$work/http.log"
        printf 'BBHYPER_PXE_BOOT_VERIFIED %s %s\n' "$firmware" "$expected"
        exit 0
    fi
    if ! kill -0 "$guest" 2>/dev/null || grep -Eq 'BBHYPER_PXE_INSTALLER_MEDIA_FAILED|Kernel panic' "$work/serial.log" 2>/dev/null; then break; fi
    sleep 1
done
tail -c 10000 "$work/serial.log" || true
cat "$work/qemu.log" "$work/http.log"
exit 1
EOF
unshare --net bash "$work/run-isolated.sh" "$work" "$expected" "$cache" "$firmware" "$bootfile" "$arguments" "$port"

#!/usr/bin/env bash
set -euo pipefail
out=$1
mkdir "$out"
root="$out/root"
mkdir -p "$root"/{dev,bin,etc,lib/modules,proc,sys,tmp,run,usr/bin,usr/sbin}
cp /bin/busybox "$root/bin"
mode=${2:-hardware}
files=()
modules=(nvme)
case "$mode" in
 hardware) files=(/usr/bin/lsblk /usr/sbin/smartctl /usr/sbin/mdadm); modules+=(raid1); package=backend/agent;;
 ha) package=cluster-engine;;
 checkpoint) modules=(virtio_pci virtio_net);;
 sealed)
    modules=(virtio_pci virtio_blk qemu_fw_cfg dm_crypt loop ext4)
    for mod in xts aesni_intel sha256_ssse3; do
      if modinfo "$mod" >/dev/null 2>&1; then modules+=("$mod"); fi
    done
    # libpthread loads the unwinder dynamically during Argon2 worker exit;
    # it is absent from the cryptsetup ELF dependency list.
    files=(/lib/x86_64-linux-gnu/libgcc_s.so.1 /usr/sbin/cryptsetup /usr/sbin/mkfs.ext4 /usr/sbin/blkid /usr/bin/openssl
           /usr/bin/qemu-img /usr/bin/qemu-io /usr/bin/python3 /usr/bin/mount /usr/bin/umount)
    mkdir -p "$root/run/lock" "$root/run/cryptsetup" "$root/usr/lib/bbhyper" "$root/etc/ssl" "$root/etc/bbhyper" "$root/var/lib/bbhyper"
    cp -a /usr/lib/python3.12 "$root/usr/lib/"
    while IFS= read -r lib; do files+=("$lib"); done < <(find /usr/lib/python3.12/lib-dynload -name '*.so')
    cp /etc/mke2fs.conf "$root/etc/"
    cp /etc/ssl/openssl.cnf "$root/etc/ssl/"
    ln -s /etc/ssl "$root/usr/lib/ssl"
    printf 'root:x:0:0:root:/root:/bin/sh\n' > "$root/etc/passwd"
    printf 'root:x:0:\n' > "$root/etc/group"
    ln -s /proc/mounts "$root/etc/mtab"
    cp "$3" "$root/usr/lib/bbhyper/bbhyper-compute"
    # Run the identical two-stage fixture as the appliance image test.
    sed -n '/^encrypted_reboot() {$/,/^PY$/p' tests/installed-appliance.sh | sed '1,4d;$d' > "$root/sealed.py"
    grep -q '^import base64' "$root/sealed.py"
    ;;
 rollout)
    files=(/usr/bin/qemu-system-x86_64)
    modules=(virtio_pci virtio_net virtio_blk)
    package=compute-engine
    mkdir -p "$root/usr/share" "$out/share"
    cp -a /usr/share/qemu /usr/share/seabios "$root/usr/share/"
    while IFS= read -r lib; do
        files+=("$lib")
    done < <(find /usr/lib -name '*tcg*x86*so')
    as --32 -o "$out/boot.o" compute-engine/testdata/live-disk-guest.s
    ld -m elf_i386 -Ttext 0x7c00 --oformat binary -o "$out/boot.raw" "$out/boot.o"
    truncate -s 32M "$out/boot.raw"
    qemu-img convert -f raw -O qcow2 -o preallocation=full "$out/boot.raw" "$out/share/vm.img"
    truncate -s 80M "$out/share/vm.img"
    ;;
 *) exit 2;;
esac
for file in "${files[@]}"; do
    cp --parents -L "$file" "$root"
    ldd "$file" | awk '/=> \// {print $3} $1 ~ /^\// {print $1}' | while read -r lib; do
        cp --parents -L "$lib" "$root"
    done
done
if [[ $mode == sealed ]]; then
    for cmd in /usr/sbin/cryptsetup /usr/sbin/mkfs.ext4 /usr/bin/qemu-img /usr/bin/qemu-io /usr/bin/python3; do
        sudo chroot "$root" /lib64/ld-linux-x86-64.so.2 --list "$cmd" >/dev/null
    done
    sudo chroot "$root" /usr/bin/python3 -B -I -c 'import ssl,ctypes,sqlite3; ctypes.CDLL("libgcc_s.so.1")'
fi
sudo cp "/boot/vmlinuz-$(uname -r)" "$out/kernel"
sudo chmod 644 "$out/kernel"
# Some runner kernels build every requested driver in.
: > "$root/modules"
for mod in "${modules[@]}"; do modprobe --show-depends "$mod"; done > "$out/modules"
awk '$1=="insmod" && !seen[$2]++ {print $2}' "$out/modules" | while read -r source; do
    name=$(basename "$source")
    file="/lib/modules/${name%%.ko*}.ko"
    case "$source" in
      *.zst) zstd -qdc "$source" > "$root$file";;
      *.xz) xz -dc "$source" > "$root$file";;
      *.gz) gzip -dc "$source" > "$root$file";;
      *) cp "$source" "$root$file";;
    esac
    echo "insmod $file" >> "$root/modules"
done
cp tests/virtual-hosts/init "$root/init"
chmod 755 "$root/init"
if [[ $mode != checkpoint && $mode != sealed ]]; then
    CGO_ENABLED=0 go test -c -ldflags="-s -w" -o "$root/probe" "./$package"
fi
pack() {
    (cd "$root"; find . -print0 | cpio --null -o -H newc | gzip -1) > "$out/$1"
}
if [[ "$mode" = rollout ]]; then
    for v in 0.1.0 0.2.0; do
        CGO_ENABLED=0 go build -ldflags="-s -w -X main.version=$v" -o "$root/bin/bbh-agent" ./backend/cmd/bbhyper-agent
        pack "initrd-$v"
    done
else
    pack initrd
fi

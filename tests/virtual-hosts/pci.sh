#!/bin/bash
# Boot a disposable IOMMU host. All PCI configuration is inside the VM.
set -euo pipefail
lab=$1
mkdir "$lab"
kernel=$(uname -r)
if [[ ${2:-} == mdev ]]; then
  sudo apt-get install -y --no-install-recommends linux-headers-generic linux-source-6.8.0
  kernel=$(basename "$(find /usr/src -maxdepth 1 -name 'linux-headers-6.8.0-*-generic' | sort -V | tail -1)" | sed 's/linux-headers-//')
  [[ $kernel == 6.8.0-*-generic ]]
  (
    cd "$lab"
    apt-get download "linux-image-$kernel" "linux-modules-$kernel" "linux-modules-extra-$kernel"
    for deb in *.deb; do dpkg-deb -x "$deb" pkg; done
    cp "pkg/boot/vmlinuz-$kernel" kernel
    tar -xf /usr/src/linux-source-6.8.0/linux-source-6.8.0.tar.bz2 --strip-components=3 --wildcards '*/samples/vfio-mdev/mdpy*'
    printf 'obj-m += mdpy.o mdpy-fb.o\n' >Makefile
    make -C "/usr/src/linux-headers-$kernel" M="$lab" modules
    if [[ -d pkg/usr/lib/modules && ! -e pkg/lib ]]; then ln -s usr/lib pkg/lib; fi
    depmod -b "$lab/pkg" "$kernel"
  )
else
  sudo cp "/boot/vmlinuz-$kernel" "$lab/kernel"
fi
sudo chmod 644 "$lab/kernel"
pack() {
  local root=$lab/$1
  shift
  mkdir -p "$root"/{dev,bin,etc,lib/modules,proc,sys,tmp,run,usr/bin,usr/sbin}
  cp /bin/busybox "$root/bin"
  cp tests/virtual-hosts/pci-init "$root/init"
  chmod +x "$root/init"
  : >"$root/modules"
  for mod in "$@"; do
    if [[ -d $lab/pkg ]]; then
      modprobe -d "$lab/pkg" -S "$kernel" --show-depends "$mod"
    else
      modprobe --show-depends "$mod"
    fi
  done > "$lab/modules"
  awk '$1=="insmod" && !seen[$2]++ {print $2}' "$lab/modules" | while read -r source; do
    file=/lib/modules/$(basename "$source" | sed 's/\.ko.*/.ko/')
    case "$source" in
      *.zst) zstd -qdc "$source" > "$root$file";;
      *.xz) xz -dc "$source" > "$root$file";;
      *.gz) gzip -dc "$source" > "$root$file";;
      *) cp "$source" "$root$file";;
    esac
    echo "insmod $file" >> "$root/modules"
  done
}
image() {
  (cd "$lab/$1"; find . -print0 | cpio --null -o -H newc | gzip -1) >"$lab/$1.cpio.gz"
}
pack child igbvf bochs
if [[ -f $lab/mdpy.ko ]]; then
  cp "$lab/mdpy-fb.ko" "$lab/child/"
  echo 'insmod /mdpy-fb.ko' >> "$lab/child/modules"
  pack host igb vfio-pci mdev
  cp "$lab/mdpy.ko" "$lab/host/"
  echo 'insmod /mdpy.ko' >> "$lab/host/modules"
else
  pack host igb vfio-pci
fi
image child
chmod 644 "$lab/child.cpio.gz"
root=$lab/host
cp "$lab/kernel" "$lab/child.cpio.gz" backend/cmd/bbhyper-compute/pci.py tests/virtual-hosts/pci-probe.py "$root/"
mkdir -p "$root/usr/share" "$root/usr/lib"
cp -a /usr/share/qemu /usr/share/seabios "$root/usr/share/"
cp -a /usr/lib/python3.12 "$root/usr/lib/"
cp -L /usr/bin/python3.12 "$root/usr/bin/python3"
cp -L /usr/bin/qemu-system-x86_64 "$root/usr/bin/"
cp -L "$(command -v ip)" "$root/usr/bin/ip"
find /usr/lib -name '*tcg*x86*so' -exec cp --parents -L '{}' "$root" \;
find "$root/usr" -type f \( -name '*.so' -o -path "$root/usr/bin/*" \) -exec ldd '{}' \; |
  awk '/=> \// {print $3} $1 ~ /^\// {print $1}' | sort -u | while read -r lib; do
    cp --parents -L "$lib" "$root"
  done
image host
sudo timeout 360 qemu-system-x86_64 -machine q35,accel=kvm,kernel-irqchip=split \
  -cpu host -smp 4 -m 4096 -device intel-iommu,intremap=on,caching-mode=on \
  -nodefaults -display none -serial stdio -no-reboot \
  -device pcie-root-port,id=nicbus,chassis=1 -device igb,bus=nicbus,netdev=n \
  -netdev user,id=n,restrict=on -device bochs-display \
  -kernel "$lab/kernel" -initrd "$lab/host.cpio.gz" \
  -append 'console=ttyS0 quiet panic=1 intel_iommu=on net.ifnames=0' | tee "$lab/log"
grep -q BBHYPER_VIRTUAL_PCI_OK "$lab/log"
if [[ -f $lab/mdpy.ko ]]; then grep -q BBH_MDEV_OK "$lab/log"; fi

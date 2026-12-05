#!/bin/bash
set -euo pipefail
umask 022

if [[ $# != 4 && $# != 5 ]]; then
    printf 'Usage: %s RELEASE-DIRECTORY TRUSTED-PUBLIC-KEY HTTP-ROOT OUTPUT-DIRECTORY [TPM-PXE-BOOT-CONFIG]\n' "$0" >&2
    exit 2
fi

release=$(realpath -- "$1")
public_key=$(realpath -- "$2")
http_root=${3%/}
output=$(realpath -m -- "$4")
boot_config=${5:-}
project=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
release_tool=${BBHYPER_RELEASE_TOOL:-bbhyper-release}
iso="$release/BBHyper-amd64.iso"
if [[ ! $http_root =~ ^http://[A-Za-z0-9._:-]+(/[A-Za-z0-9._/-]+)?$ ]]; then
    printf 'Use an HTTP address on the provisioning network.\n' >&2
    exit 2
fi
if [[ -e $output || -L $output ]]; then
    printf 'The PXE output path already exists.\n' >&2
    exit 2
fi
if [[ $# == 5 ]]; then
    if [[ ! $boot_config =~ ^[A-Za-z0-9_-]{1,1536}$ ]]; then
        printf 'Use the TPM PXE boot configuration copied from BBHyper management.\n' >&2
        exit 2
    fi
    "$release_tool" verify-pxe-boot-config --config "$boot_config"
fi

"$release_tool" verify --manifest "$release/release-manifest.json" --signature "$release/release-manifest.sig" \
    --public-key "$public_key" --directory "$release" --artifact BBHyper-amd64.iso
checksum=$(sha256sum -- "$iso")
checksum=${checksum%% *}
server=${http_root#http://}
authority=${server%%/*}
prefix=${server#"$authority"}
staging=$(mktemp -d "$(dirname -- "$output")/.bbhyper-pxe.XXXXXXXX")
trap 'rm -rf -- "$staging"' EXIT

install -d "$staging"/{tftp,http/install}
xorriso -osirrox on -indev "$iso" -extract /install/vmlinuz "$staging/http/install/vmlinuz"
bash "$project/installer/build-pxe-initrd.sh" "$iso" "$staging/http/install/initrd.gz"
cp --reflink=auto -- "$iso" "$staging/http/BBHyper-amd64.iso"
printf '%s  %s\n' "$checksum" "$staging/http/BBHyper-amd64.iso" | sha256sum --status -c

for platform in i386-pc x86_64-efi; do
    grub-mknetdir --directory="/usr/lib/grub/$platform" --net-directory="$staging/tftp" --subdir=/boot/grub
done
test -s "$staging/tftp/boot/grub/i386-pc/core.0"
test -s "$staging/tftp/boot/grub/x86_64-efi/core.efi"
cat > "$staging/tftp/boot/grub/grub.cfg" <<EOF
set default=0
set timeout=8
insmod http
insmod linux
menuentry 'Install BBHyper' {
    linux (http,$authority)$prefix/install/vmlinuz bbhyper.pxe-url=$http_root/BBHyper-amd64.iso bbhyper.pxe-sha256=$checksum bbhyper.guided=1 console=tty0 --- quiet
    initrd (http,$authority)$prefix/install/initrd.gz
}
menuentry 'Install BBHyper (serial console)' {
    linux (http,$authority)$prefix/install/vmlinuz bbhyper.pxe-url=$http_root/BBHyper-amd64.iso bbhyper.pxe-sha256=$checksum bbhyper.guided=1 console=ttyS0,115200 --- quiet
    initrd (http,$authority)$prefix/install/initrd.gz
}
EOF
if xorriso -osirrox on -indev "$iso" -extract /boot/grub/install_start.cfg "$staging/installer-menu.cfg" >/dev/null 2>&1 &&
    grep -Fq 'bbhyper.join=prompt' "$staging/installer-menu.cfg"; then
    cat >> "$staging/tftp/boot/grub/grub.cfg" <<EOF
menuentry 'Install BBHyper with host registration' {
    linux (http,$authority)$prefix/install/vmlinuz bbhyper.pxe-url=$http_root/BBHyper-amd64.iso bbhyper.pxe-sha256=$checksum bbhyper.guided=1 bbhyper.join=prompt console=tty0 --- quiet
    initrd (http,$authority)$prefix/install/initrd.gz
}
menuentry 'Install BBHyper with host registration (serial console)' {
    linux (http,$authority)$prefix/install/vmlinuz bbhyper.pxe-url=$http_root/BBHyper-amd64.iso bbhyper.pxe-sha256=$checksum bbhyper.guided=1 bbhyper.join=prompt console=ttyS0,115200 --- quiet
    initrd (http,$authority)$prefix/install/initrd.gz
}
EOF
fi
if [[ -n $boot_config ]]; then
    if ! grep -Fxq '# BBHyper PXE TPM enrollment v1' "$staging/installer-menu.cfg"; then
        printf 'The signed installer does not support TPM PXE registration.\n' >&2
        exit 2
    fi
    cat >> "$staging/tftp/boot/grub/grub.cfg" <<EOF
set default=bbh-pxe-tpm
menuentry 'Install BBHyper with TPM host registration' --id bbh-pxe-tpm {
    linux (http,$authority)$prefix/install/vmlinuz bbhyper.pxe-url=$http_root/BBHyper-amd64.iso bbhyper.pxe-sha256=$checksum bbhyper.guided=1 bbhyper.pxe-tpm=$boot_config console=tty0 --- quiet
    initrd (http,$authority)$prefix/install/initrd.gz
}
menuentry 'Install BBHyper with TPM host registration (serial console)' --id bbh-pxe-tpm-serial {
    linux (http,$authority)$prefix/install/vmlinuz bbhyper.pxe-url=$http_root/BBHyper-amd64.iso bbhyper.pxe-sha256=$checksum bbhyper.guided=1 bbhyper.pxe-tpm=$boot_config console=ttyS0,115200 --- quiet
    initrd (http,$authority)$prefix/install/initrd.gz
}
EOF
fi
rm -f -- "$staging/installer-menu.cfg"
for platform in i386-pc x86_64-efi; do
    cp -- "$staging/tftp/boot/grub/grub.cfg" "$staging/tftp/boot/grub/$platform/grub.cfg"
done
chmod 0755 "$staging"
mv -T --no-clobber -- "$staging" "$output"
if [[ -e $staging ]]; then
    printf 'The PXE output path became occupied during preparation.\n' >&2
    exit 1
fi
trap - EXIT

printf 'Serve %s/http at %s\n' "$output" "$http_root"
printf 'TFTP root: %s/tftp\n' "$output"
printf 'BIOS bootfile: boot/grub/i386-pc/core.0\n'
printf 'UEFI bootfile: boot/grub/x86_64-efi/core.efi\n'

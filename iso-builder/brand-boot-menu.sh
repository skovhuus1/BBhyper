#!/bin/bash
set -euo pipefail

# live-build runs this hook inside binary/ before generating checksums.
branding=../config/bbh-brand
install -m 0644 "$branding/bios.png" isolinux/splash.png
install -m 0644 "$branding/uefi.png" boot/grub/splash.png

grep -q '^include live.cfg$' isolinux/menu.cfg
grep -q '^label installstart$' isolinux/install.cfg
grep -q 'menuentry.*Start installer' boot/grub/install_start.cfg
grep -q 'source.*install_start.cfg' boot/grub/grub.cfg

sed -i 's/^menu title Boot menu.*/menu title BBHyper boot menu/; /^include live.cfg$/d; /^include install.cfg$/i include bbh-install.cfg\ninclude live.cfg' isolinux/menu.cfg
sed -i '/^label installstart$/,/^$/d' isolinux/install.cfg
cat > isolinux/bbh-install.cfg <<'EOF'
label bbh-install
    menu label ^Install BBHyper
    menu default
    linux /install/vmlinuz
    initrd /install/initrd.gz
    append vga=788 apt-setup/use_mirror=false bbhyper.guided=1 --- quiet

label bbh-install-managed
    menu label Install BBHyper with host ^registration
    linux /install/vmlinuz
    initrd /install/initrd.gz
    append vga=788 apt-setup/use_mirror=false bbhyper.guided=1 bbhyper.join=prompt --- quiet
EOF
sed -i '/^[[:space:]]*menu default$/d; s/\^Live system (amd64)/^BBHyper media status/; s/Live system (amd64 fail-safe mode)/BBHyper media status (safe mode)/' isolinux/live.cfg
sed -i 's/^timeout 0$/timeout 80/' isolinux/isolinux.cfg
sed -i 's/#76a1d0ff/#ff28374a/g' isolinux/stdmenu.cfg

sed -i '/^set default=0$/a set timeout=8' boot/grub/config.cfg
sed -i 's/Start installer/Install BBHyper/; s/ --- quiet/ bbhyper.guided=1 --- quiet/' boot/grub/install_start.cfg
cat >> boot/grub/install_start.cfg <<'EOF'

# BBHyper PXE TPM enrollment v1
menuentry 'Install BBHyper with host registration' {
    linux /install/vmlinuz apt-setup/use_mirror=false bbhyper.guided=1 bbhyper.join=prompt --- quiet
    initrd /install/initrd.gz
}
EOF
sed -i '/^source[[:space:]]*\/boot\/grub\/install_start.cfg$/d; /^source \/boot\/grub\/config.cfg$/a source /boot/grub/install_start.cfg
    s/Live system (amd64)/BBHyper media status/; s/Live system (amd64 fail-safe mode)/BBHyper media status (safe mode)/' boot/grub/grub.cfg

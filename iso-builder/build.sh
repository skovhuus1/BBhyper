#!/bin/bash
set -euo pipefail
umask 022

if [[ $(id -u) != 0 || $(uname -m) != x86_64 || $# != 2 ]]; then
    echo "Build on amd64 Debian as root with the appliance artifacts and an output directory." >&2
    exit 2
fi

# APT can scan up to the open-file limit when /proc is unmounted in the build chroot.
open_file_limit=$(ulimit -Sn)
if [[ $open_file_limit == unlimited ]] || (( open_file_limit > 65536 )); then
    ulimit -Sn 65536
fi

root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
appliance=$(realpath -- "$1")
output=$(realpath -m -- "$2")
version=${BBHYPER_VERSION:-0.1.0}
for file in bbhyper bbhyper-agent bbhyper-compute bbhyper-release bbhyper-account-seed web/index.html; do
    test -s "$appliance/$file"
done

work=$(mktemp -d)
trap 'cd -- "$work"; lb clean >/dev/null 2>&1 || true; cd /; rm -rf -- "$work"' EXIT
cd -- "$work"

lb config \
    --mode debian --distribution trixie --architecture amd64 \
    --binary-image iso-hybrid --bootloaders "syslinux grub-efi" \
    --debian-installer live --debian-installer-distribution trixie \
    --debian-installer-gui false \
    --mirror-bootstrap https://deb.debian.org/debian/ \
    --mirror-chroot-security https://security.debian.org/debian-security/ \
    --mirror-debian-installer https://deb.debian.org/debian/ \
    --archive-areas "main contrib non-free-firmware" --firmware-binary true --firmware-chroot true \
    --apt-options "--yes -o Acquire::Retries=5" \
    --apt-recommends false --apt-source-archives false --memtest none \
    --iso-volume BBHYPER --iso-application BBHyper --iso-publisher BBHyper \
    --bootappend-live "boot=live console=ttyS0,115200 console=tty0 quiet splash" \
    --bootappend-install "apt-setup/use_mirror=false"

install -d config/includes.chroot/usr/lib/bbhyper config/includes.chroot/usr/share/bbhyper/web config/hooks/normal
cp -a -- "$root/host-os/rootfs/." config/includes.chroot/
python3 "$root/iso-builder/render-brand.py" config/bbh-brand "$version"
boot_theme=config/includes.chroot/usr/share/bbhyper/boot
install -d -m 0755 "$boot_theme"
grub-mkfont -s 32 -r 0x20-0x7e -o "$boot_theme/host-title.pf2" /usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf
bash "$root/host-os/rootfs/usr/lib/bbhyper/bbhyper-init" --render-host-boot-menu "$boot_theme" "$version"
if [[ $version == *-beta.* ]]; then
    # Beta 1 uses the existing prerelease signer, never the retired key.
    install -Dm0644 "$root/security/release-trust/bbh-development-dev162-ed25519.pem" \
        config/includes.chroot/etc/bbhyper/update-keys/bbh-development-dev162-ed25519.pem
elif [[ $version == *-dev.* ]]; then
    install -Dm0644 "$root/security/release-trust/bbh-development-ed25519.pem" \
        config/includes.chroot/etc/bbhyper/update-keys/bbh-development-ed25519.pem
    install -Dm0644 "$root/security/release-trust/bbh-development-dev162-ed25519.pem" \
        config/includes.chroot/etc/bbhyper/update-keys/bbh-development-dev162-ed25519.pem
fi
install -m 0644 config/bbh-brand/wordmark.png config/includes.chroot/usr/share/plymouth/themes/bbhyper/wordmark.png
install -m 0755 "$root/iso-builder/brand-boot-menu.sh" config/hooks/normal/0950-bbhyper-brand.hook.binary
cp -a -- "$appliance/web/." config/includes.chroot/usr/share/bbhyper/web/
for file in bbhyper bbhyper-agent bbhyper-compute bbhyper-release; do
    install -m 0755 "$appliance/$file" "config/includes.chroot/usr/lib/bbhyper/$file"
done
printf 'BBHyper %s\n' "$version" > config/includes.chroot/etc/bbhyper/version
find config/includes.chroot -type d -exec chmod 0755 {} +
find config/includes.chroot -type f -exec chmod 0644 {} +
chmod 0755 config/includes.chroot/usr/lib/bbhyper/bbhyper config/includes.chroot/usr/lib/bbhyper/bbhyper-*
chmod 0755 config/includes.chroot/usr/lib/systemd/system-generators/bbh-local-datastores
install -m 0755 "$root/host-os/prepare.hook.chroot" config/hooks/normal/0900-bbhyper.hook.chroot
install -Dm0644 "$root/host-os/packages.list.chroot" config/package-lists/bbhyper.list.chroot
install -Dm0644 "$root/host-os/quorum.packages.list.chroot" config/package-lists/bbhyper-quorum.list.chroot
install -Dm0644 "$root/installer/preseed.cfg" config/includes.installer/preseed.cfg
install -Dm0644 "$root/installer/storage.templates" config/includes.installer/usr/share/bbhyper-installer/storage.templates
install -Dm0755 "$root/installer/storage-preflight.sh" config/includes.installer/usr/lib/partman/init.d/15bbh_storage_preflight
install -Dm0644 "$root/installer/guided-launch.sh" config/includes.installer/usr/lib/debian-installer.d/S68bbhyper-guided
install -Dm0755 "$root/installer/guided-wizard.sh" config/includes.installer/usr/lib/bbhyper-installer/wizard
install -Dm0644 "$root/installer/guided-raid.sh" config/includes.installer/usr/lib/bbhyper-installer/guided-raid.sh
install -Dm0755 "$root/installer/raid-efi.sh" config/includes.installer/usr/lib/bbhyper-installer/raid-efi
install -Dm0755 "$root/installer/raid-efi-finish.sh" config/includes.installer/usr/lib/finish-install.d/22bbh_raid_efi
install -Dm0755 "$appliance/bbhyper-account-seed" config/includes.installer/usr/lib/bbhyper-installer/account-seed
install -Dm0755 "$root/installer/install-role.sh" config/includes.installer/usr/lib/finish-install.d/25bbh_installer_role
install -Dm0755 "$root/installer/install-web-account.sh" config/includes.installer/usr/lib/finish-install.d/26bbh_installer_account
install -Dm0755 "$root/installer/managed-join-media.sh" config/includes.installer/usr/lib/finish-install.d/27bbh_managed_join
install -Dm0644 "$root/installer/guided.templates" config/includes.installer/usr/share/bbhyper-installer/guided.templates
install -Dm0644 /usr/lib/user-setup/reserved-usernames config/includes.installer/usr/share/bbhyper-installer/reserved-usernames

lb build

shopt -s nullglob
images=(*.iso)
[[ ${#images[@]} == 1 ]]
boot=$(xorriso -indev "${images[0]}" -report_el_torito plain 2>&1)
grep -q 'BIOS' <<< "$boot"
grep -q 'UEFI' <<< "$boot"
for package in 'partman-xfs_*.udeb' 'xfsprogs-udeb_*.udeb' 'xfs-modules-*.udeb' \
    'partman-auto-raid_*.udeb' 'mdadm-udeb_*.udeb' 'md-modules-*.udeb'; do
    files=$(xorriso -indev "${images[0]}" -find /pool-udeb -name "$package" -type f -exec echo --)
    if [[ -z $files ]]; then
        printf 'The offline installer is missing %s.\n' "$package" >&2
        exit 1
    fi
done
xorriso -osirrox on -indev "${images[0]}" -extract /install/initrd.gz "$work/final-installer-initrd.gz"
install -d "$work/installed-initrd-files"
installer_hook=usr/lib/partman/init.d/15bbh_storage_preflight
installer_templates=usr/share/bbhyper-installer/storage.templates
wizard=usr/lib/bbhyper-installer/wizard
raid_helper=usr/lib/bbhyper-installer/guided-raid.sh
raid_efi=usr/lib/bbhyper-installer/raid-efi
raid_finish=usr/lib/finish-install.d/22bbh_raid_efi
account_seed=usr/lib/bbhyper-installer/account-seed
role_hook=usr/lib/finish-install.d/25bbh_installer_role
account_hook=usr/lib/finish-install.d/26bbh_installer_account
join_hook=usr/lib/finish-install.d/27bbh_managed_join
wizard_launcher=usr/lib/debian-installer.d/S68bbhyper-guided
wizard_templates=usr/share/bbhyper-installer/guided.templates
wizard_usernames=usr/share/bbhyper-installer/reserved-usernames
(
    cd -- "$work/installed-initrd-files"
    gzip -dc "$work/final-installer-initrd.gz" |
        cpio --extract --make-directories --no-absolute-filenames --quiet \
            "$installer_hook" "./$installer_hook" "$installer_templates" "./$installer_templates" \
            "$wizard" "./$wizard" "$raid_helper" "./$raid_helper" "$wizard_launcher" "./$wizard_launcher" \
            "$raid_efi" "./$raid_efi" "$raid_finish" "./$raid_finish" \
            "$account_seed" "./$account_seed" "$account_hook" "./$account_hook" \
            "$role_hook" "./$role_hook" "$join_hook" "./$join_hook" \
            "$wizard_templates" "./$wizard_templates" "$wizard_usernames" "./$wizard_usernames"
    if [[ ! -x $installer_hook ]] || ! cmp --silent "$installer_hook" "$root/installer/storage-preflight.sh" ||
        ! cmp --silent "$installer_templates" "$root/installer/storage.templates" || \
        [[ ! -x $wizard ]] || ! cmp --silent "$wizard" "$root/installer/guided-wizard.sh" || \
        ! cmp --silent "$raid_helper" "$root/installer/guided-raid.sh" || \
        [[ ! -x $raid_efi ]] || ! cmp --silent "$raid_efi" "$root/installer/raid-efi.sh" || \
        [[ ! -x $raid_finish ]] || ! cmp --silent "$raid_finish" "$root/installer/raid-efi-finish.sh" || \
        [[ ! -x $account_seed ]] || ! cmp --silent "$account_seed" "$appliance/bbhyper-account-seed" || \
        [[ ! -x $role_hook ]] || ! cmp --silent "$role_hook" "$root/installer/install-role.sh" || \
        [[ ! -x $account_hook ]] || ! cmp --silent "$account_hook" "$root/installer/install-web-account.sh" || \
        [[ ! -x $join_hook ]] || ! cmp --silent "$join_hook" "$root/installer/managed-join-media.sh" || \
        ! cmp --silent "$wizard_launcher" "$root/installer/guided-launch.sh" || \
        ! cmp --silent "$wizard_templates" "$root/installer/guided.templates" || \
        ! cmp --silent "$wizard_usernames" /usr/lib/user-setup/reserved-usernames; then
        printf 'The ISO installer initramfs does not contain the BBHyper guide and storage protection.\n' >&2
        exit 1
    fi
)
xorriso -osirrox on -indev "${images[0]}" -extract /live/filesystem.squashfs "$work/final-rootfs.squashfs"
unsquashfs -cat "$work/final-rootfs.squashfs" usr/sbin/zpool usr/sbin/zgenhostid >/dev/null
if unsquashfs -cat "$work/final-rootfs.squashfs" var/lib/dkms/mok.key >/dev/null 2>&1; then
    printf 'The ISO root filesystem must not contain a private DKMS key.\n' >&2
    exit 1
fi
if unsquashfs -cat "$work/final-rootfs.squashfs" etc/hostid >/dev/null 2>&1; then
    printf 'The ISO root filesystem must not contain a shared OpenZFS hostid.\n' >&2
    exit 1
fi
root_listing=$(LC_ALL=C unsquashfs -lln -max-depth 2 "$work/final-rootfs.squashfs")
for path in / /etc /usr /usr/lib /usr/share; do
    if ! awk -v path="squashfs-root${path%/}" '
        $1 == "drwxr-xr-x" && $2 == "0/0" && $NF == path { found = 1 }
        END { exit !found }
    ' <<< "$root_listing"; then
        printf 'The ISO directory %s must have owner 0:0 and mode 0755.\n' "$path" >&2
        exit 1
    fi
done
mkdir -p -- "$output"
install -m 0644 "${images[0]}" "$output/.BBHyper-amd64.iso.partial"
mv -T -- "$output/.BBHyper-amd64.iso.partial" "$output/BBHyper-amd64.iso"
(cd -- "$output" && sha256sum BBHyper-amd64.iso > SHA256SUMS)

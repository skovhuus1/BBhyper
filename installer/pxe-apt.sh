#!/bin/sh
set -eu

[ -s /bbhyper-pxe/media-ready ] && [ -s /cdrom/.disk/info ] || exit 0
[ "${ROOT:-}" = /target ] || exit 0

. /usr/share/debconf/confmodule

# The verified ISO is already mounted and has no physical CD drive to reopen.
db_set cdrom-detect/hybrid true
db_set apt-setup/disable-cdrom-entries true

mkdir -p /target/media/cdrom /target/etc/apt/apt.conf.d
if ! awk '$2 == "/target/media/cdrom" { found = 1 } END { exit !found }' /proc/mounts; then
    mount --bind /cdrom /target/media/cdrom
fi

cat > /target/etc/apt/apt.conf.d/00NoMountCDROM <<'APT'
APT::CDROM::NoMount "true";
Acquire::cdrom::AutoDetect "false";
Dir::Media::MountPath "/media/cdrom";
APT

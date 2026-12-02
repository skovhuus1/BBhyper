#!/bin/sh
set -eu

setup=/run/bbhyper-installer
[ -f "$setup/guided" ] || exit 0
credentials=/target/var/lib/bbhyper/credentials
if [ ! -f "$setup/local-account" ] && [ -s "$credentials/initial-account" ]; then
    exit 0
fi
test -s "$setup/local-account"
test -s "$setup/web-account"
install -d -m 0700 "$credentials"
install -m 0600 "$setup/web-account" "$credentials/initial-account.pending"
# Keep the password out of preseed processing so both accounts receive the exact input.
chroot /target /usr/sbin/chpasswd --crypt-method YESCRYPT < "$setup/local-account"
mv -f "$credentials/initial-account.pending" "$credentials/initial-account"
rm -f -- "$setup/local-account" "$setup/web-account"

#!/bin/sh
set -eu
umask 077

# These files are supplied by the isolated acceptance fixture, never by the ISO.
role=$(cat /bbh-lab-role)
address=$(cat /bbh-lab-address)
mac=$(cat /bbh-lab-mac)
case "$role:$address:$mac" in
    all-in-one:10.77.34.2:52:54:00:bb:34:02|compute:10.77.34.3:52:54:00:bb:34:03|compute:10.77.34.4:52:54:00:bb:34:04) ;;
    *) exit 1 ;;
esac

IFS= read -r password < /bbh-lab-password
if [ "$role" = all-in-one ]; then
    setup=/run/bbhyper-installer
    install -d -m 0700 "$setup"
    printf '%s\n' "$role" > "$setup/role"
    printf 'bbhyper-ci:%s\n' "$password" > "$setup/local-account"
    printf 'bbhyper-ci\n%s' "$password" | /usr/lib/bbhyper-installer/account-seed > "$setup/web-account"
    touch "$setup/guided"
else
    # The boot-selected compute role enrolls through management after installation.
    # Enable the test account without opening the installer's guided join prompt.
    printf 'bbhyper-ci:%s\n' "$password" | chroot /target /usr/sbin/chpasswd --crypt-method YESCRYPT
fi
unset password

install -d -m 0755 /target/etc/bbhyper /target/etc/systemd/network /target/etc/ssh/sshd_config.d \
    /target/etc/ssh/authorized_keys /target/etc/sudoers.d
printf '%s\n' "$address" > /target/etc/bbhyper/management-address
chmod 0644 /target/etc/bbhyper/management-address
printf '%s\n' "$role" > /target/etc/bbhyper/rolling-lab-role
cat > /target/etc/systemd/network/80-bbh-lab.network <<NETWORK
[Match]
MACAddress=$mac

[Network]
Address=$address/29
LinkLocalAddressing=no
IPv6AcceptRA=no
NETWORK
if [ "$role" = compute ]; then
    cat > /target/etc/systemd/network/80-bbh-guest-uplink.network <<NETWORK
[Match]
MACAddress=52:54:00:bb:35:0${address##*.}

[Link]
RequiredForOnline=no

[Network]
LinkLocalAddressing=no
IPv6AcceptRA=no
NETWORK
fi
chroot /target /usr/bin/systemctl enable systemd-networkd.service systemd-networkd-wait-online.service

install -m 0600 /bbh-lab-host-key /target/etc/ssh/ssh_host_ed25519_key
install -m 0644 /bbh-lab-host-key.pub /target/etc/ssh/ssh_host_ed25519_key.pub
install -m 0644 /bbh-lab-client.pub /target/etc/ssh/authorized_keys/bbhyper-ci
cat > /target/etc/ssh/sshd_config.d/01-bbh-lab.conf <<'SSH'
AuthorizedKeysFile /etc/ssh/authorized_keys/%u
AuthenticationMethods publickey
PasswordAuthentication no
KbdInteractiveAuthentication no
SSH
printf '%s\n' 'bbhyper-ci ALL=(root) NOPASSWD: ALL' > /target/etc/sudoers.d/bbh-lab
chmod 0440 /target/etc/sudoers.d/bbh-lab

#!/bin/sh
set -eu

tools=/usr/lib/bbhyper-installer/pxe-tools/busybox
case "$1" in
    bound|renew)
        "$tools" ifconfig "$interface" "$ip" netmask "$subnet" up
        gateway=${router:-}
        gateway=${gateway%% *}
        if [ -n "$gateway" ]; then
            "$tools" ip route replace default via "$gateway" dev "$interface"
        fi
        if [ -n "${dns:-}" ]; then
            : > /etc/resolv.conf
            for nameserver in $dns; do
                if printf '%s\n' "$nameserver" | "$tools" grep -Eq '^([0-9]{1,3}\.){3}[0-9]{1,3}$'; then
                    printf 'nameserver %s\n' "$nameserver" >> /etc/resolv.conf
                fi
            done
        fi
        ;;
esac

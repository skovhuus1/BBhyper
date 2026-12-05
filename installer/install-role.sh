#!/bin/sh
set -efu

setup=/run/bbhyper-installer
if [ -f "$setup/guided" ]; then
    role=$(cat "$setup/role")
else
    role=all-in-one
    configured=no
    for argument in $(cat /proc/cmdline); do
        case "$argument" in
            bbhyper.role=*)
                [ "$configured" = no ] || exit 1
                role=${argument#*=}
                configured=yes
                ;;
        esac
    done
fi

case "$role" in
    all-in-one) ;;
    compute|backup|quorum)
        install -d -m 0755 /target/etc/bbhyper
        install -m 0644 /dev/null "/target/etc/bbhyper/$role-only"
        ;;
    *)
        printf 'Unknown BBHyper installation role: %s\n' "$role" >&2
        exit 1
        ;;
esac

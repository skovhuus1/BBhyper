#!/bin/sh
# This hook is present only in the probe's disposable initrd overlay.
(
    set -eu
    trap 'printf "BBHYPER_GUIDED_ROLE_FAILED\n" >/dev/ttyS1; poweroff -f' EXIT
    mkdir -p /target/etc/bbhyper
    markers=/target/etc/bbhyper
    hook=/usr/lib/finish-install.d/25bbh_installer_role
    case " $(cat /proc/cmdline) " in
        *" bbhyper.guided=1 "*)
            . /usr/lib/debian-installer.d/S68bbhyper-guided
            setup=/run/bbhyper-installer
            test -f "$setup/guided"
            test -s "$setup/local-account"
            "$hook"
            role=$(cat "$setup/role")
            case "$role" in
                compute|backup|quorum) test -f "$markers/$role-only"; test ! -e "$setup/web-account" ;;
                all-in-one)
                    test ! -e "$markers/compute-only"
                    test ! -e "$markers/backup-only"
                    test ! -e "$markers/quorum-only"
                    test -s "$setup/web-account"
                    ;;
                *) exit 1 ;;
            esac
            printf 'BBHyper 0.1.0-test\n' > /target/etc/bbhyper/version
            LC_CTYPE=C.UTF-8 debconf -o d-i /usr/lib/finish-install.d/27bbh_managed_join
            test ! -e /target/etc/bbhyper/management-join.json
            ;;
        *" bbh.test-invalid-role=1 "*)
            if "$hook"; then exit 1; fi
            test ! -e "$markers/compute-only"
            test ! -e "$markers/backup-only"
            test ! -e "$markers/quorum-only"
            role=invalid
            ;;
        *)
            "$hook"
            role=all-in-one
            if [ -f "$markers/compute-only" ]; then role=compute; fi
            if [ -f "$markers/backup-only" ]; then role=backup; fi
            if [ -f "$markers/quorum-only" ]; then role=quorum; fi
            ;;
    esac
    printf 'BBHYPER_GUIDED_ROLE_OK %s\n' "$role" >/dev/ttyS1
    trap - EXIT
    poweroff -f
)

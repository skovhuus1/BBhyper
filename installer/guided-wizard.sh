#!/bin/sh
set -eu
umask 077

. /usr/share/debconf/confmodule
db_x_loadtemplatefile /usr/share/bbhyper-installer/guided.templates d-i
db_register debian-installer/language debconf/language
db_settitle bbhyper/setup/title
db_capb backup

ask() {
    db_fset "bbhyper/setup/$1" seen false
    db_input critical "bbhyper/setup/$1"
    db_go
}

get() {
    db_get "bbhyper/setup/$1"
    printf '%s' "$RET"
}

try_again() {
    db_capb
    ask "$1"
    db_capb backup
}

is_ipv4() {
    printf '%s\n' "$1" | awk -F. 'NF == 4 {
        for (i = 1; i <= 4; i++) if ($i !~ /^[0-9]+$/ || length($i) > 3 || $i > 255) exit 1
        valid = 1
    } END { if (!valid) exit 1 }'
}

network_interfaces=auto
for interface in /sys/class/net/*; do
    name=${interface##*/}
    case "$name" in lo|*[!a-zA-Z0-9_.:-]*) continue ;; esac
    [ -e "$interface" ] && network_interfaces="$network_interfaces, $name"
done
db_subst bbhyper/setup/interface INTERFACES "$network_interfaces"

step=welcome
while :; do
    case "$step" in
        welcome)
            db_capb
            ask welcome
            db_capb backup
            step=locale
            ;;
        locale)
            if ask locale; then
                locale=$(get locale)
                db_set debian-installer/locale "$locale"
                db_set debconf/language "${locale%%_*}"
                db_settitle bbhyper/setup/title
                step=keyboard
            else step=welcome
            fi ;;
        keyboard)
            if ask keyboard; then step=timezone; else step=locale; fi ;;
        timezone)
            if ask timezone; then step=hostname; else step=keyboard; fi ;;
        hostname)
            if ! ask hostname; then step=timezone; continue; fi
            hostname=$(get hostname)
            case "$hostname" in
                ''|-*|*-|*[!a-zA-Z0-9-]*) try_again invalid-hostname; continue ;;
            esac
            if [ "${#hostname}" -gt 63 ]; then try_again invalid-hostname; continue; fi
            step=network ;;
        network)
            if ! ask network; then step=hostname; continue; fi
            network=$(get network)
            step=interface
            [ "$network" != offline ] || step=role
            ;;
        interface)
            if ! ask interface; then step=network; continue; fi
            interface=$(get interface)
            if [ "$network" = static ]; then step=address; else step=role; fi ;;
        address)
            if ! ask address; then step=interface; continue; fi
            address=$(get address)
            ip=${address%/*}
            prefix=${address##*/}
            case "$prefix" in ''|*[!0-9]*) try_again invalid-address; continue ;; esac
            if ! is_ipv4 "$ip" || [ "${#prefix}" -gt 2 ] || [ "$prefix" -lt 1 ] || [ "$prefix" -gt 32 ]; then
                try_again invalid-address
                continue
            fi
            mask=$(awk -v prefix="$prefix" 'BEGIN {
                for (i=0; i<4; i++) {
                    bits = prefix > 8 ? 8 : prefix
                    printf "%s%d", i ? "." : "", 256 - 2^(8-bits)
                    prefix -= bits
                }
            }')
            step=gateway ;;
        gateway)
            if ! ask gateway; then step=address; continue; fi
            gateway=$(get gateway)
            if [ -n "$gateway" ] && ! is_ipv4 "$gateway"; then try_again invalid-ip; continue; fi
            step=dns ;;
        dns)
            if ! ask dns; then step=gateway; continue; fi
            dns=$(get dns)
            if [ -n "$dns" ] && ! is_ipv4 "$dns"; then try_again invalid-ip; continue; fi
            step=role ;;
        role)
            if ! ask role; then
                case "$network" in offline) step=network ;; static) step=dns ;; *) step=interface ;; esac
                continue
            fi
            role=$(get role)
            case "$role" in all-in-one|compute|backup|quorum) ;; *) exit 1 ;; esac
            step=account ;;
        account)
            if [ "$role" = all-in-one ]; then account_question=account; else account_question=node-account; fi
            if ! ask "$account_question"; then step=role; continue; fi
            username=$(get "$account_question")
            case "$username" in
                ''|[!a-z]*|*[!a-z0-9_-]*|root|bbhyper|user|admin|postgres|www-data)
                    try_again invalid-account; continue ;;
            esac
            if [ "${#username}" -gt 32 ] || grep -q "^$username:" /etc/passwd ||
                grep -Fxq -- "$username" /usr/share/bbhyper-installer/reserved-usernames; then
                try_again invalid-account
                continue
            fi
            step=password ;;
        password)
            if ! ask password; then step=account; continue; fi
            password=$(get password)
            if [ "${#password}" -lt 8 ] || [ "${#password}" -gt 128 ] ||
                printf '%s' "$password" | LC_ALL=C grep -q '[[:cntrl:]]'; then
                try_again invalid-password
                continue
            fi
            step=repeat ;;
        repeat)
            if ! ask repeat; then step=password; continue; fi
            if [ "$(get repeat)" != "$password" ]; then try_again password-mismatch; step=password; continue; fi
            if [ "$role" = all-in-one ] && ! printf '%s\n%s' "$username" "$password" |
                /usr/lib/bbhyper-installer/account-seed > "$BBHYPER_SETUP_DIR/web-account"; then
                try_again invalid-password
                step=password
                continue
            fi
            break ;;
    esac
done

{
    printf 'd-i debian-installer/locale string %s\n' "$(get locale)"
    printf 'd-i keyboard-configuration/xkb-keymap select %s\n' "$(get keyboard)"
    printf 'd-i time/zone string %s\n' "$(get timezone)"
    printf 'd-i netcfg/get_hostname string %s\n' "$hostname"
    printf 'd-i netcfg/hostname string %s\n' "$hostname"
    printf 'd-i netcfg/get_domain string local\n'
    if [ "$network" = offline ]; then
        printf 'd-i netcfg/enable boolean false\n'
    else
        printf 'd-i netcfg/choose_interface select %s\n' "$interface"
        if [ "$network" = static ]; then
            printf 'd-i netcfg/disable_autoconfig boolean true\n'
            printf 'd-i netcfg/get_ipaddress string %s\n' "$ip"
            printf 'd-i netcfg/get_netmask string %s\n' "$mask"
            printf 'd-i netcfg/get_gateway string %s\n' "${gateway:-none}"
            printf 'd-i netcfg/get_nameservers string %s\n' "$dns"
            printf 'd-i netcfg/confirm_static boolean true\n'
        fi
    fi
    printf 'd-i passwd/user-fullname string %s\n' "$username"
    printf 'd-i passwd/username string %s\n' "$username"
    cat <<'EOF'
d-i passwd/user-password-crypted password !
d-i passwd/root-login boolean false
d-i clock-setup/utc boolean true
d-i clock-setup/ntp boolean false
d-i anna/choose_modules string partman-xfs, partman-auto-raid
d-i partman-auto/method string regular
d-i partman-auto/disk string
d-i partman-auto/choose_recipe select atomic
d-i partman-partitioning/confirm_write_new_label boolean true
d-i partman/choose_partition select finish
d-i partman/confirm boolean true
d-i partman/confirm_nooverwrite boolean true
d-i grub-installer/only_debian boolean true
d-i grub-installer/bootdev string default
d-i apt-setup/use_mirror boolean false
d-i pkgsel/run_tasksel boolean false
d-i popularity-contest/participate boolean false
d-i finish-install/reboot_in_progress note
EOF
} > "$BBHYPER_SETUP_DIR/answers"
printf '%s\n' "$role" > "$BBHYPER_SETUP_DIR/role"
printf '%s:%s\n' "$username" "$password" > "$BBHYPER_SETUP_DIR/local-account"
unset password
db_reset bbhyper/setup/password
db_reset bbhyper/setup/repeat

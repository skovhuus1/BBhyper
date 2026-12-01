#!/bin/sh
set -eu
export LC_ALL=C
export PATH=/usr/sbin:/usr/bin:/sbin:/bin

emit() {
    section=$1
    shift
    if output=$("$@" 2>/dev/null); then
        printf '%s:' "$section"
        printf '%s' "$output" | base64 -w0
        printf '\n'
    else
        printf '%s:-\n' "$section"
    fi
}

memory() {
    awk '/^MemTotal:/ {print $2; found=1} END {exit !found}' /proc/meminfo
}

flags() {
    if [ -c /dev/kvm ] && [ -r /dev/kvm ] && [ -w /dev/kvm ]; then
        printf '%s\n' kvm_device
    fi
    [ ! -d /run/systemd/system ] || printf '%s\n' systemd
    [ ! -e /etc/xensource-inventory ] || printf '%s\n' xcp
    [ ! -d /etc/pve ] || printf '%s\n' proxmox
    [ ! -d /etc/vmware ] || printf '%s\n' vmware
    if [ -e /etc/bbhyper-agent/agent-id ] || [ -e /usr/lib/bbhyper/bbhyper-agent ]; then
        printf '%s\n' bbhyper
    fi
    return 0
}

guests() {
    for folder in /etc/bbhyper/vms /etc/libvirt/qemu /etc/pve/qemu-server; do
        if [ -d "$folder" ]; then
            find -H "$folder" -maxdepth 1 -type f \( -name '*.json' -o -name '*.xml' -o -name '*.conf' \) -printf 'vm\n' || return 1
        fi
    done
    for folder in /var/lib/lxc /var/lib/bbhyper-lxc; do
        if [ -d "$folder" ]; then
            find -H "$folder" -mindepth 2 -maxdepth 2 -type f -name config -printf 'container\n' || return 1
        fi
    done
    return 0
}

emit uid id -u
[ "$(id -u)" = 0 ] || exit 0
emit hostname hostname
emit kernel uname -s -m -r
emit os cat /etc/os-release
emit cpu lscpu --json
emit memory memory
emit disks lsblk --json --bytes --tree --output NAME,TYPE,SIZE,FSTYPE,PTTYPE,MODEL,RO,RM,MOUNTPOINTS
emit interfaces ip -json address show
emit routes4 ip -json route show default
emit routes6 ip -json -6 route show default
emit ssh_connection printf '%s' "${SSH_CONNECTION:-}"
emit space df -P -B1 / /var
emit services systemctl list-units --type=service --state=running --no-legend --no-pager --plain
emit processes ps -eo comm=
emit guests guests
emit flags flags

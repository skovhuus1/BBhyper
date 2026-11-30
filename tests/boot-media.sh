#!/bin/bash

mount_media() {
    local image=$1 media=$2
    mkdir -p -- "$media"
    mount -t iso9660 -o loop,ro,nosuid,nodev,noexec -- "$image" "$media"
}

close_media() {
    local work=$1
    if mountpoint -q "$work/media"; then
        umount -- "$work/media" || return 1
    fi
    rm -rf -- "$work"
}

boot_file() {
    local file=$1
    if [[ ! -s $file || ! -f $file || -L $file ]]; then
        printf 'Missing a regular boot file at %s\n' "$file" >&2
        ls -l -- "$(dirname -- "$file")" >&2
        return 1
    fi
    printf '%s\n' "$file"
}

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

one_media_file() {
    local directory=$1 pattern=$2
    local files=()
    mapfile -d '' -t files < <(find "$directory" -maxdepth 1 -type f -name "$pattern" -print0)
    if ((${#files[@]} != 1)); then
        printf 'Expected one %s under %s, got %d\n' "$pattern" "$directory" "${#files[@]}" >&2
        ls -l -- "$directory" >&2
        return 1
    fi
    printf '%s\n' "${files[0]}"
}

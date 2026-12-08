#!/bin/bash
set -euo pipefail

if (( $# != 5 )); then
    echo "Usage: $0 pack|unpack APPLIANCE_DIR ARCHIVE_DIR COMMIT VERSION" >&2
    exit 2
fi

operation=$1
appliance=$2
archive=$3
commit=$4
version=$5

case "$operation" in
    pack)
        mkdir -p -- "$archive"
        git_commit=$(git rev-parse HEAD)
        test "$commit" = "$git_commit"
        printf '%s\n' "$commit" > "$archive/source-commit"
        printf '%s\n' "$version" > "$archive/version"
        tar -C "$appliance" -czf "$archive/appliance.tar.gz" .
        (cd -- "$archive" && sha256sum appliance.tar.gz source-commit version > SHA256SUMS)
        ;;
    unpack)
        (cd -- "$archive" && sha256sum --strict --check SHA256SUMS)
        if [[ $(< "$archive/source-commit") != "$commit" || $(< "$archive/version") != "$version" ]]; then
            echo 'The appliance archive was built from another commit or version.' >&2
            exit 1
        fi
        mkdir -p -- "$appliance"
        if [[ -n $(find "$appliance" -mindepth 1 -print -quit) ]]; then
            echo 'The appliance destination must be empty.' >&2
            exit 1
        fi
        tar --no-same-owner -xzf "$archive/appliance.tar.gz" -C "$appliance"
        ;;
    *)
        printf 'Unknown archive operation: %s\n' "$operation" >&2
        exit 2
        ;;
esac

#!/bin/bash
set -euo pipefail

test "$#" = 1
binary=$(realpath -- "$1")
test -x "$binary"
fixture="bbh-metadata-test-$(cat /proc/sys/kernel/random/uuid)"
source="$fixture-source"
target="$fixture-target"
cleanup() {
    docker rm -f "$source" "$target" >/dev/null 2>&1 || true
}
trap cleanup EXIT
for node in "$source" "$target"; do
    docker run --detach --name "$node" --network none --memory 384m \
        -e POSTGRES_HOST_AUTH_METHOD=trust postgres:17-alpine >/dev/null
    for ((attempt=0; attempt<30; attempt++)); do
        if docker exec "$node" pg_isready -U postgres >/dev/null; then break; fi
        sleep 1
    done
    docker exec "$node" pg_isready -U postgres >/dev/null
done
BBHYPER_TEST_METADATA_POSTGRES_SOURCE="$source" BBHYPER_TEST_METADATA_POSTGRES_TARGET="$target" \
    "$binary" -test.v -test.run '^TestNativePlatformMetadataPostgres$' -test.timeout 1m

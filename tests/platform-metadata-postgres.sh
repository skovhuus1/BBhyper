#!/bin/bash
set -euo pipefail

test "$#" = 1
binary=$(realpath -- "$1")
cd "$(dirname "$0")/.."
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
    # The image briefly starts another server while initializing its data directory.
    ready='test "$(cat /proc/1/comm)" = postgres && pg_isready -U postgres'
    for ((attempt=0; attempt<35; attempt++)); do
        if docker exec "$node" sh -ec "$ready" >/dev/null; then break; fi
        sleep 1
    done
    if ! docker exec "$node" sh -ec "$ready" >/dev/null; then
        docker logs --tail 30 "$node" >&2
        exit 1
    fi
done
BBHYPER_TEST_METADATA_POSTGRES_SOURCE="$source" BBHYPER_TEST_METADATA_POSTGRES_TARGET="$target" \
    "$binary" -test.v -test.run '^TestNativePlatformMetadataPostgres$' -test.timeout 1m

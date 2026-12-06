#!/usr/bin/env bash
set -euo pipefail

fixture=${1:?Specify the runner checkout.}
commit=7fd671981a56f6c812d48c911aaf956ef03af508
browser_image=bbh-appliance-browser:playwright-1.64.1
browser_image_id=sha256:100d197c9725c49515c89cf8bb4130ab0a1b9fa7678b873b8e4ff52aaa5d7234
stage=$(mktemp -d /var/tmp/bbh-vm-network.XXXXXXXX)
trap 'rm -rf -- "$stage"' EXIT

test "$(docker image inspect "$browser_image" --format '{{.Id}}')" = "$browser_image_id"
git init --quiet "$stage/source"
git -C "$stage/source" fetch --quiet --depth=1 --no-tags https://github.com/skovhuus1/BBhyper.git "$commit"
git -C "$stage/source" checkout --quiet --detach FETCH_HEAD
test "$(git -C "$stage/source" rev-parse HEAD)" = "$commit"
cp -- "$fixture/tests/fixtures/bb-vm-network-first-steps.cjs" "$stage/browser.cjs"

docker run --rm --workdir /app \
    --mount "type=bind,src=$stage/source/frontend,dst=/app" \
    node:24-bookworm-slim sh -ec 'npm ci && npm run build'
docker run --rm --network none --shm-size 256m \
    --mount "type=bind,src=$stage/source/frontend/dist,dst=/dist,readonly" \
    --mount "type=bind,src=$stage/browser.cjs,dst=/input/browser.cjs,readonly" \
    "$browser_image_id" node /input/browser.cjs /dist
printf 'BBHYPER_VM_NETWORK_BROWSER_OK %s\n' "$commit"

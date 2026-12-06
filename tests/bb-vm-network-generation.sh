#!/usr/bin/env bash
set -euo pipefail

commit=ca33c4fd532b1ed8b8517905873aeb826b5413d3
browser_image=bbh-appliance-browser:playwright-1.64.1
browser_image_id=sha256:100d197c9725c49515c89cf8bb4130ab0a1b9fa7678b873b8e4ff52aaa5d7234
stage=$(mktemp -d /var/tmp/bbh-vm-network-generation.XXXXXXXX)
trap 'rm -rf -- "$stage"' EXIT

test "$(docker image inspect "$browser_image" --format '{{.Id}}')" = "$browser_image_id"
git init --quiet "$stage/source"
git -C "$stage/source" fetch --quiet --depth=1 --no-tags https://github.com/skovhuus1/BBhyper.git "$commit"
git -C "$stage/source" checkout --quiet --detach FETCH_HEAD
test "$(git -C "$stage/source" rev-parse HEAD)" = "$commit"

docker run --rm --workdir /app \
    --mount "type=bind,src=$stage/source/frontend,dst=/app" \
    node:24-bookworm-slim sh -ec 'npm ci && npm run build'
docker run --rm --network none --shm-size 256m --env NODE_PATH=/usr/lib/node_modules/playwright/node_modules:/usr/lib/node_modules \
    --mount "type=bind,src=$stage/source/frontend/dist,dst=/dist,readonly" \
    --mount "type=bind,src=$stage/source/tests/vm-network-browser.cjs,dst=/input/browser.cjs,readonly" \
    "$browser_image_id" sh -ec '
        export NODE_PATH="$NODE_PATH:$(dirname "$(node -p "require.resolve(\"playwright/package.json\")")")/node_modules"
        node /input/browser.cjs /dist
    '
printf 'BBHYPER_VM_NETWORK_GENERATION_OK %s\n' "$commit"

#!/bin/bash
set -euo pipefail
umask 077

if [[ $# != 7 ]]; then
    echo "Usage: sign-release.sh RELEASE_TOOL RELEASE_DIR VERSION CHANNEL COMMIT PRIVATE_KEY PUBLIC_KEY" >&2
    exit 2
fi

tool=$(realpath -- "$1")
output=$(realpath -- "$2")
version=$3
channel=$4
commit=$5
private_key=$(realpath -- "$6")
public_key=$(realpath -- "$7")
base_assets=(BBHyper-amd64.iso bbhyper-update-amd64.tar.zst SBOM.json release-manifest.json)
signature=release-manifest.sig

cd -- "$output"
for asset in "${base_assets[@]}" SHA256SUMS; do
    if [[ ! -f $asset || ! -s $asset || -L $asset ]]; then
        echo "Missing regular release file $asset." >&2
        exit 1
    fi
done

work=$(mktemp -d -- "$output/.signing.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT

sha256sum --binary -- "${base_assets[@]}" | sed 's/ \*/  /' > "$work/unsigned-sha"
sed 's/ \*/  /' SHA256SUMS > "$work/input-sha"
if ! cmp -s -- "$work/unsigned-sha" "$work/input-sha"; then
    if [[ ! -f $signature || -L $signature ]]; then
        echo "The unsigned checksum list does not match the test artifact." >&2
        exit 1
    fi
    sha256sum --binary -- "${base_assets[@]}" "$signature" | sed 's/ \*/  /' > "$work/signed-sha"
    cmp -- "$work/signed-sha" "$work/input-sha"
fi

python3 - "$version" "$channel" "$commit" <<'PYTHON'
import json
import sys
from pathlib import Path

manifest = json.loads(Path("release-manifest.json").read_bytes())
expected = tuple(sys.argv[1:])
actual = tuple(manifest.get(field) for field in ("version", "channel", "commit"))
if actual != expected:
    sys.exit("The test artifact does not match the authorized release version, channel and commit.")
PYTHON

"$tool" sign --manifest release-manifest.json --private-key "$private_key" > "$work/$signature"
"$tool" verify --manifest release-manifest.json --signature "$work/$signature" --public-key "$public_key" --directory .

# Archive the final signature together with the other checksummed release files.
cp -- "$work/unsigned-sha" "$work/SHA256SUMS"
hash=$(sha256sum --binary -- "$work/$signature")
printf '%s  %s\n' "${hash%% *}" "$signature" >> "$work/SHA256SUMS"
chmod 0644 "$work/$signature" "$work/SHA256SUMS"
mv -fT -- "$work/$signature" "$signature"
mv -fT -- "$work/SHA256SUMS" SHA256SUMS

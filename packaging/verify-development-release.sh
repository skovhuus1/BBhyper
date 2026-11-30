#!/bin/bash
set -euo pipefail
umask 077

if [[ $# != 3 ]]; then
    echo "Usage: verify-development-release.sh APPLIANCE_DIR IMAGE_DIR VERSION" >&2
    exit 2
fi

root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
appliance=$(realpath -- "$1")
output=$(realpath -- "$2")
version=$3
release="$appliance/bbhyper-release"
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT

test "$("$appliance/bbhyper-agent" --version)" = "$version"
bash "$root/packaging/build-update.sh" "$appliance" "$output" "$version"
test "$(tar --zstd -xOf "$output/bbhyper-update-amd64.tar.zst" ./etc/bbhyper/version)" = "BBHyper $version"
xorriso -osirrox on -indev "$output/BBHyper-amd64.iso" \
    -extract /live/filesystem.packages "$work/debian-packages"
python3 "$root/packaging/sbom.py" --debian-manifest "$work/debian-packages" \
    --appliance "$appliance" --npm-lock "$root/frontend/package-lock.json" \
    --version "$version" > "$work/SBOM.json"
install -m 0644 "$work/SBOM.json" "$output/SBOM.json"
"$release" manifest --directory "$output" --version "$version" \
    --commit "$(git -C "$root" rev-parse HEAD)" > "$work/release-manifest.json"
openssl genpkey -algorithm ED25519 -out "$work/test-signing.pem"
openssl pkey -in "$work/test-signing.pem" -pubout -out "$work/test-trust.pem"
"$release" sign --manifest "$work/release-manifest.json" --private-key "$work/test-signing.pem" > "$work/test.sig"
"$release" verify --manifest "$work/release-manifest.json" --signature "$work/test.sig" \
    --public-key "$work/test-trust.pem" --directory "$output"
mkdir -- "$work/node-import"
install -m 0600 "$output/bbhyper-update-amd64.tar.zst" "$work/node-import/"
"$release" verify --manifest "$work/release-manifest.json" --signature "$work/test.sig" \
    --public-key "$work/test-trust.pem" --directory "$work/node-import" --artifact bbhyper-update-amd64.tar.zst
install -m 0644 "$work/release-manifest.json" "$output/release-manifest.json"
checksums=$(mktemp "$output/.SHA256SUMS.XXXXXX")
trap 'rm -f -- "$checksums"; rm -rf -- "$work"' EXIT
(cd -- "$output" && sha256sum BBHyper-amd64.iso bbhyper-update-amd64.tar.zst SBOM.json release-manifest.json) > "$checksums"
chmod 0644 "$checksums"
mv -fT -- "$checksums" "$output/SHA256SUMS"

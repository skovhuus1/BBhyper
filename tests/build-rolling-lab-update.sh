#!/bin/bash
set -euo pipefail
umask 077

if [[ $# != 3 ]]; then
    printf 'Usage: %s APPLIANCE_DIR OUTPUT_DIR INSTALLED_VERSION\n' "$0" >&2
    exit 2
fi

root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
appliance=$(realpath -- "$1")
output=$(realpath -m -- "$2")
installed=$3
if [[ ! $installed =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)-dev\.[0-9]+$ ]]; then
    printf 'The rolling-update lab requires a development ISO version.\n' >&2
    exit 2
fi
version="${BASH_REMATCH[1]}.${BASH_REMATCH[2]}.$((BASH_REMATCH[3] + 1))-dev.0"
test ! -e "$output"
test "$("$appliance/bbhyper-agent" --version)" = "$installed"
work=$(mktemp -d "$(dirname -- "$output")/.rolling-update.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT

mkdir "$work/appliance" "$work/package"
for asset in bbhyper bbhyper-compute bbhyper-release web; do
    ln -s "$appliance/$asset" "$work/appliance/$asset"
done
(
    cd -- "$root"
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-X main.version=$version" \
        -o "$work/appliance/bbhyper-agent" ./backend/cmd/bbhyper-agent
)
test "$("$work/appliance/bbhyper-agent" --version)" = "$version"
package="$work/package"
bash "$root/packaging/build-update.sh" "$work/appliance" "$package" "$version"
test "$(tar --zstd -xOf "$package/bbhyper-update-amd64.tar.zst" ./etc/bbhyper/version)" = "BBHyper $version"

# The private lab installs only the update archive. The manifest format also
# requires ISO and SBOM entries, which are metadata fixtures for this test.
printf 'BBHyper rolling-update lab metadata fixture\n' > "$package/BBHyper-amd64.iso"
printf '{"description":"Disposable BBHyper rolling-update lab fixture"}\n' > "$package/SBOM.json"
release="$appliance/bbhyper-release"
"$release" manifest --directory "$package" --version "$version" --channel development \
    --commit "$(git -C "$root" rev-parse HEAD)" > "$package/release-manifest.json"
openssl genpkey -algorithm ED25519 -out "$work/signing.pem"
openssl pkey -in "$work/signing.pem" -pubout -out "$package/lab-trust.pem"
"$release" sign --manifest "$package/release-manifest.json" --private-key "$work/signing.pem" > "$package/release-manifest.sig"
"$release" verify --manifest "$package/release-manifest.json" --signature "$package/release-manifest.sig" \
    --public-key "$package/lab-trust.pem" --directory "$package" --artifact bbhyper-update-amd64.tar.zst
rm -- "$package/BBHyper-amd64.iso" "$package/SBOM.json"
mv -T -- "$package" "$output"

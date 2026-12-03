#!/bin/bash
set -euo pipefail
umask 077

if [[ $# != 3 && $# != 4 ]]; then
    echo "Usage: verify-development-release.sh APPLIANCE_DIR IMAGE_DIR VERSION [CHANNEL]" >&2
    exit 2
fi

root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
appliance=$(realpath -- "$1")
output=$(realpath -- "$2")
version=$3
channel=${4:-development}
release="$appliance/bbhyper-release"
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT

test "$("$appliance/bbhyper-agent" --version)" = "$version"
bash "$root/packaging/build-update.sh" "$appliance" "$output" "$version"
test "$(tar --zstd -xOf "$output/bbhyper-update-amd64.tar.zst" ./etc/bbhyper/version)" = "BBHyper $version"
xorriso -osirrox on -indev "$output/BBHyper-amd64.iso" \
    -extract /live/filesystem.packages "$work/debian-packages"
grep -q -E '^multipath-tools[[:space:]]' "$work/debian-packages"
grep -q -E '^etcd-server[[:space:]]' "$work/debian-packages"
python3 "$root/packaging/sbom.py" --debian-manifest "$work/debian-packages" \
    --appliance "$appliance" --npm-lock "$root/frontend/package-lock.json" \
    --version "$version" > "$work/SBOM.json"
install -m 0644 "$work/SBOM.json" "$output/SBOM.json"
"$release" manifest --directory "$output" --version "$version" --channel "$channel" \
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
install -m 0600 "$work/release-manifest.json" "$work/node-import/release-manifest.json"
install -m 0600 "$work/test.sig" "$work/node-import/release-manifest.sig"
if [[ -n ${BBHYPER_TEST_INSTALLED_UPDATER:-} || -n ${BBHYPER_TEST_INSTALLED_VERSION:-} ]]; then
    test -n "${BBHYPER_TEST_INSTALLED_UPDATER:-}"
    test -n "${BBHYPER_TEST_INSTALLED_VERSION:-}"
    bash "$root/packaging/check-upgrade-plan.sh" "$BBHYPER_TEST_INSTALLED_UPDATER" "$BBHYPER_TEST_INSTALLED_VERSION" \
        "$work/node-import" "$version" "$channel" "$work/test-trust.pem"
fi
stage=(
    --directory "$work/node-import" --public-key "$work/test-trust.pem"
    --cache "$work/update-cache" --channel "$channel"
)
"$release" stage "${stage[@]}" --installed-version 0.0.0-0 > "$work/staged.json"
"$release" stage "${stage[@]}" --installed-version 0.0.0-0 > "$work/reused.json"
install -d "$work/system/etc/bbhyper" "$work/system/usr/lib"
printf 'ID=debian\nVERSION_CODENAME=trixie\n' > "$work/system/usr/lib/os-release"
printf 'BBHyper 0.0.0-0\n' > "$work/system/etc/bbhyper/version"
printf 'Local config fixture\n' > "$work/system/etc/bbhyper/nginx.conf"
"$release" plan-node --system-root "$work/system" --directory "$work/node-import" \
    --public-key "$work/test-trust.pem" --channel "$channel" > "$work/node-plan.json"
plan_id=$(python3 -c 'import json, sys; print(json.load(sys.stdin)["planId"])' < "$work/node-plan.json")
prepare=(
    --system-root "$work/system" --directory "$work/node-import" --public-key "$work/test-trust.pem"
    --channel "$channel" --expect-plan "$plan_id" --transaction-dir "$work/transactions"
)
"$release" prepare-node "${prepare[@]}" > "$work/prepared.json"
"$release" prepare-node "${prepare[@]}" > "$work/reused-plan.json"
python3 - "$work" "$version" <<'PYTHON'
import hashlib
import json
import sys
from pathlib import Path

work = Path(sys.argv[1])
first = json.loads((work / "staged.json").read_bytes())
second = json.loads((work / "reused.json").read_bytes())
plan = json.loads((work / "node-plan.json").read_bytes())
prepared = json.loads((work / "prepared.json").read_bytes())
reused_plan = json.loads((work / "reused-plan.json").read_bytes())
release_id = hashlib.sha256((work / "release-manifest.json").read_bytes()).hexdigest()
assert first["id"] == second["id"] == release_id
assert first["manifest"]["version"] == sys.argv[2]
assert not first["reused"] and second["reused"]
assert plan["id"] == release_id
assert plan["installedVersion"] == "0.0.0-0" and plan["manifest"] == first["manifest"]
actions = {file["path"]: file["action"] for file in plan["files"]}
assert actions["etc/bbhyper/version"] == "replace"
assert actions["etc/bbhyper/nginx.conf"] == "review-config"
assert actions["usr/lib/bbhyper/bbhyper-agent"] == "add"
assert (work / "system/etc/bbhyper/nginx.conf").read_bytes() == b"Local config fixture\n"
assert (work / "system/etc/bbhyper/version").read_bytes() == b"BBHyper 0.0.0-0\n"
assert prepared["plan"] == reused_plan["plan"] == plan
assert not prepared["reused"] and reused_plan["reused"]
transaction = work / "transactions" / plan["planId"]
config_snapshot = hashlib.sha256(b"etc/bbhyper/nginx.conf").hexdigest()
assert (transaction / "before" / config_snapshot).read_bytes() == b"Local config fixture\n"
PYTHON
if "$release" stage "${stage[@]}" --installed-version "$version" > "$work/blocked.txt" 2>&1; then
    echo "The update cache accepted the installed version." >&2
    exit 1
fi
grep -Fxq 'release must be newer than the installed BBHyper version' "$work/blocked.txt"
install -m 0644 "$work/release-manifest.json" "$output/release-manifest.json"
checksums=$(mktemp "$output/.SHA256SUMS.XXXXXX")
trap 'rm -f -- "$checksums"; rm -rf -- "$work"' EXIT
(cd -- "$output" && sha256sum BBHyper-amd64.iso bbhyper-update-amd64.tar.zst SBOM.json release-manifest.json) > "$checksums"
chmod 0644 "$checksums"
mv -fT -- "$checksums" "$output/SHA256SUMS"

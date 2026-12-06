#!/bin/bash
set -euo pipefail
export LC_ALL=C

if [[ $# -lt 3 || $# -gt 4 ]]; then
    echo "Usage: build-node-dependencies.sh BBHYPER_RELEASE SIGNING_KEY OUTPUT_DIR [PACKAGE_LIST]" >&2
    exit 2
fi

root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
release=$(realpath -- "$1")
key=$(realpath -- "$2")
output=$(realpath -m -- "$3")
profile=${4:-$root/host-os/packages.list.chroot}
if [[ -e $output || -L $output ]]; then
    echo "The dependency output path must be new." >&2
    exit 1
fi
if [[ $(dpkg --print-architecture) != amd64 ]] || ! grep -Fxq VERSION_CODENAME=trixie /usr/lib/os-release; then
    echo "Use an isolated Debian 13 amd64 build host." >&2
    exit 1
fi

mkdir -p -- "$(dirname -- "$output")"
work=$(mktemp -d "$(dirname -- "$output")/.bbhyper-deps.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
chmod 0755 "$work"
install -d -m 0755 "$work/lists" "$work/archives" "$work/repo/pool" "$work/empty"
touch "$work/status"
awk 'NF && $1 !~ /^#/ { print }' "$profile" > "$work/profile"
if [[ $# == 3 ]]; then
    printf '%s\n' linux-image-amd64 >> "$work/profile"
fi
sort -u -o "$work/profile" "$work/profile"
mapfile -t packages < "$work/profile"
if [[ ${#packages[@]} == 0 ]]; then
    echo "The dependency package profile is empty." >&2
    exit 1
fi
for name in "${packages[@]}"; do
    [[ $name =~ ^[a-z0-9][a-z0-9+.-]{1,127}$ ]]
done

cat > "$work/debian.list" <<'EOF'
deb [arch=amd64 signed-by=/usr/share/keyrings/debian-archive-keyring.gpg] https://deb.debian.org/debian trixie main contrib
deb [arch=amd64 signed-by=/usr/share/keyrings/debian-archive-keyring.gpg] https://deb.debian.org/debian trixie-updates main contrib
deb [arch=amd64 signed-by=/usr/share/keyrings/debian-archive-keyring.gpg] https://deb.debian.org/debian-security trixie-security main contrib
EOF
options=(
    -o "Dir::Etc::sourcelist=$work/debian.list"
    -o "Dir::Etc::sourceparts=$work/empty"
    -o Dir::Etc::preferences=/dev/null
    -o "Dir::Etc::preferencesparts=$work/empty"
    -o "Dir::State::lists=$work/lists"
    -o "Dir::State::status=$work/status"
    -o "Dir::Cache::archives=$work/archives"
    -o Dir::Cache::pkgcache=
    -o Dir::Cache::srcpkgcache=
    -o Acquire::Languages=none
    -o APT::Update::Error-Mode=any
)
apt-get "${options[@]}" update
apt-get "${options[@]}" --yes --no-install-recommends --download-only install "${packages[@]}"

shopt -s nullglob
archives=("$work/archives/"*.deb)
if [[ ${#archives[@]} == 0 ]]; then
    echo "The Debian resolver did not retrieve any package archives." >&2
    exit 1
fi
for archive in "${archives[@]}"; do
    checksum=$(sha256sum -- "$archive")
    install -m 0644 -- "$archive" "$work/repo/pool/${checksum%% *}.deb"
done
for archive in "$work/repo/pool/"*.deb; do
    filename=${archive##*/}
    dpkg-deb --field "$archive"
    printf 'Filename: ./pool/%s\nSize: %s\nSHA256: %s\n\n' "$filename" "$(stat -c %s -- "$archive")" "${filename%.deb}"
done > "$work/repo/Packages"
"$release" dependencies-manifest --directory "$work/repo" --packages "$work/profile" > "$work/repo/node-dependencies.json"
"$release" sign-dependencies --manifest "$work/repo/node-dependencies.json" --private-key "$key" > "$work/repo/node-dependencies.sig"
mv -T --no-clobber -- "$work/repo" "$output"
test ! -d "$work/repo"

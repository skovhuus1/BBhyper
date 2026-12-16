#!/bin/bash
set -euo pipefail

packages=(
    binutils bubblewrap busybox-static cpio dosfstools e2fsprogs grub-pc-bin mtools ovmf
    python3-pil qemu-system-x86 qemu-utils squashfs-tools swtpm tesseract-ocr tesseract-ocr-eng xorriso zstd
)

if [[ ${GITHUB_ACTIONS:-} != true ]] || ! grep -qx 'VERSION_CODENAME=noble' /etc/os-release; then
    sudo apt-get update
    sudo apt-get install -y --no-install-recommends "${packages[@]}"
    exit 0
fi

apt_network=(-o Acquire::http::Timeout=20 -o Acquire::https::Timeout=20 -o Acquire::Retries=1)
fetch_packages() {
    sudo timeout --kill-after=15s 3m apt-get "${apt_network[@]}" "$@" -o APT::Update::Error-Mode=any update &&
        sudo timeout --kill-after=15s 3m apt-get "${apt_network[@]}" "$@" install \
            -y --download-only --no-install-recommends "${packages[@]}"
}

sources_options=()
if ! fetch_packages; then
    echo 'The runner mirror did not complete the download. Trying the Ubuntu archive over HTTPS.'
    sources=$(mktemp --suffix=.list)
    trap 'rm -f -- "$sources"' EXIT
    cat > "$sources" <<'LIST'
deb [signed-by=/usr/share/keyrings/ubuntu-archive-keyring.gpg] https://archive.ubuntu.com/ubuntu noble main restricted universe multiverse
deb [signed-by=/usr/share/keyrings/ubuntu-archive-keyring.gpg] https://archive.ubuntu.com/ubuntu noble-updates main restricted universe multiverse
deb [signed-by=/usr/share/keyrings/ubuntu-archive-keyring.gpg] https://security.ubuntu.com/ubuntu noble-security main restricted universe multiverse
LIST
    sources_options=(-o "Dir::Etc::sourcelist=$sources" -o Dir::Etc::sourceparts=- -o APT::Get::List-Cleanup=false)
    # A mirror may be replacing its indexes between InRelease and Packages.
    # Retry the complete signed index set without relaxing verification.
    for delay in 10 30 60; do
        if fetch_packages "${sources_options[@]}"; then break; fi
        if [[ $delay == 60 ]]; then exit 1; fi
        sleep "$delay"
    done
fi

sudo env DEBIAN_FRONTEND=noninteractive apt-get "${sources_options[@]}" install \
    -y --no-download --no-install-recommends "${packages[@]}"

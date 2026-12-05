#!/usr/bin/env bash
# Run the BBHyper CI checks on the Debian WSL distribution used by BB.
set -euo pipefail

suite=${1:?Specify a test suite.}
export BBHYPER_VERSION=${2:?Specify a development version.}
export BBHYPER_RELEASE_CHANNEL=development
source_dir=$(pwd -P)
tmp=$(mktemp -d /var/tmp/bbhyper-tests.XXXXXX)
export TMPDIR="$tmp"
trap 'rm -rf -- "$tmp"' EXIT
build="$source_dir/.bbhyper-build"
mkdir -p "$build"/{appliance,image}

run_step() {
    local title=$1 start=$SECONDS result=0
    shift
    printf '\n::group::%s\n' "$title"
    "$@" || result=$?
    printf '::endgroup::\n%s: %ss (exit %s)\n' "$title" "$((SECONDS-start))" "$result"
    return "$result"
}

native() {
    local iso="$build/image/BBHyper-amd64.iso" qemu="$build/appliance/bbhyper-qemu.test"
    local guest="$build/console-guest-debian.iso" disk_guest="$build/disk-io-guest.iso"
    local registry=022b2ad17b393895d1d1657c193f42e9779ff6fb
    if ! command -v mkfs.vfat >/dev/null || ! command -v mcopy >/dev/null; then
        mkdir "$tmp/runtime"
        (cd "$tmp/runtime" && apt-get download dosfstools mtools &&
            for package in ./*.deb; do dpkg-deb --extract "$package" "$tmp/runtime"; done)
        export PATH="$tmp/runtime/usr/sbin:$tmp/runtime/usr/bin:$PATH"
    fi
    run_step Kravregister python3 scripts/sync-feature-registry.py --check
    run_step Publiceringskontrol python3 packaging/test-publish-github-release.py
    run_step Appliance docker build --platform linux/amd64 --build-arg BBHYPER_VERSION \
        --target appliance-artifacts --output "type=local,dest=$build/appliance" .
    run_step 'QEMU, KVM og ISO' env BBHYPER_TEST_QEMU=1 BBHYPER_REQUIRE_KVM=1 \
        "$qemu" -test.v -test.run '^TestNative(QEMU|ExternalISO)$'

    git init --quiet "$tmp/updater"
    git -C "$tmp/updater" fetch --quiet --depth=1 --no-tags https://github.com/skovhuus1/BBhyper.git "$registry"
    git -C "$tmp/updater" checkout --quiet --detach FETCH_HEAD
    test "$(git -C "$tmp/updater" rev-parse HEAD)" = "$registry"
    run_step 'Tidligere updater' docker run --rm --ulimit nofile=65536:65536 --env CGO_ENABLED=0 \
        --workdir /src --mount "type=bind,src=$tmp/updater,dst=/src,readonly" \
        --mount "type=bind,src=$build,dst=/output" \
        --mount type=volume,src=bbhyper-ci-go-mod,dst=/go/pkg/mod \
        --mount type=volume,src=bbhyper-ci-go-build,dst=/root/.cache/go-build \
        golang:1.27.4-bookworm go build -buildvcs=false -trimpath -o /output/bbhyper-release-dev83 ./backend/cmd/bbhyper-release
    run_step ISO-builder docker build -f iso-builder/Dockerfile -t bbhyper-iso-builder-actions .
    run_step 'Byg offline-ISO' docker run --rm --privileged --ulimit nofile=65536:65536 --env BBHYPER_VERSION \
        --mount "type=bind,src=$source_dir,dst=/src,readonly" \
        --mount "type=bind,src=$build/appliance,dst=/appliance,readonly" \
        --mount "type=bind,src=$build/image,dst=/output" bbhyper-iso-builder-actions
    (cd "$build/image" && sha256sum --check SHA256SUMS)
    run_step 'Opdateringspakke og manifest' env BBHYPER_TEST_INSTALLED_UPDATER="$build/bbhyper-release-dev83" \
        BBHYPER_TEST_INSTALLED_VERSION=0.1.0-dev.83 bash packaging/verify-development-release.sh \
        "$build/appliance" "$build/image" "$BBHYPER_VERSION" "$BBHYPER_RELEASE_CHANNEL"
    (cd "$build/image" && sha256sum --check SHA256SUMS)
    run_step 'Offline boot' bash tests/iso_smoke.sh "$iso" "$BBHYPER_VERSION"
    local signing="$tmp/redfish-fixture"
    local release_tool="$build/appliance/bbhyper-release"
    mkdir "$signing"
    openssl genpkey -algorithm ED25519 -out "$signing/key.pem"
    openssl pkey -in "$signing/key.pem" -pubout -out "$signing/public.pem"
    "$release_tool" sign --manifest "$build/image/release-manifest.json" --private-key "$signing/key.pem" > "$signing/manifest.sig"
    for firmware in bios uefi; do
        run_step "Redfish $firmware" python3 tests/redfish-installer-probe.py "$release_tool" "$iso" \
            "$build/image/release-manifest.json" "$signing/manifest.sig" "$signing/public.pem" "$firmware"
    done
    # WSL's host kernel does not exist in /boot as a Linux guest kernel.
    run_step 'Byg kompatibel gæst' bash tests/build-console-guest.sh "$guest" "$iso"
    run_step 'Grafisk gæst, ACPI og diskvækst' env BBHYPER_TEST_GUEST_ACPI=1 BBHYPER_TEST_DISK_RESIZE=1 \
        BBHYPER_TEST_GRAPHICAL_ISO="$guest" "$qemu" -test.v -test.run '^TestNativeGraphicalGuest$'
    run_step 'Byg gæst til disk-I/O' env BBHYPER_TEST_DISK_LIMITS=1 bash tests/build-console-guest.sh "$disk_guest" "$iso"
    run_step 'Disk-I/O og tynd allokering' env BBHYPER_TEST_DISK_IO_ISO="$disk_guest" \
        "$qemu" -test.v -test.run '^TestNative(DiskLimits|ThinSystemDisk)$'
    local result=0 minio="$tmp/minio-s3-fixture"
    curl --fail --location --silent --show-error --retry 3 --output "$minio" \
        https://github.com/minio/minio/releases/download/RELEASE.2025-09-07T16-13-09Z/minio.linux-amd64
    printf '%s  %s\n' 7c5bd8512c6e966455b1d198209358b2d191c77a83ab377c4073281065fb855f "$minio" | sha256sum --check
    run_step Offlineinstallation env BBHYPER_TEST_INSTALLED_S3_MINIO="$minio" BBHYPER_TEST_MANAGED_JOIN_MEDIA=1 \
        bash tests/iso_install_smoke.sh "$iso" "$build/appliance/bbhyper-media.test" \
        "$build/appliance/bbhyper-console.test" "$guest" || result=1
    run_step 'BIOS og UEFI RAID 1' bash tests/iso_raid_install_smoke.sh "$iso" both || result=1
    return "$result"
}

case "$suite" in
    native)
        test -c /dev/kvm
        for program in cc xorriso grub-mkrescue qemu-system-x86_64; do command -v "$program" >/dev/null; done
        native
        ;;
    *) printf 'Ukendt testpakke: %s\n' "$suite" >&2; exit 2 ;;
esac

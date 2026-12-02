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
project_id=${tmp##*.}
project_id=${project_id,,}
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

go_container() {
    docker run --rm --ulimit nofile=65536:65536 --workdir /src \
        --mount "type=bind,src=$source_dir,dst=/src,readonly" \
        --mount "type=bind,src=$build,dst=/output" \
        --mount type=volume,src=bbhyper-ci-go-mod,dst=/go/pkg/mod \
        --mount type=volume,src=bbhyper-ci-go-build,dst=/root/.cache/go-build \
        "$@"
}

quality() (
    set -euo pipefail
    local project="bbhyper-quality-$project_id" fixture
    docker network create "$project" >/dev/null
    trap 'docker rm -f "$project-db" >/dev/null 2>&1 || true; docker network rm "$project" >/dev/null' EXIT
    docker run -d --name "$project-db" --network "$project" --network-alias postgres \
        --env POSTGRES_DB=notifications --env POSTGRES_USER=fixture \
        --env POSTGRES_PASSWORD=local-ci-fixture postgres:17-alpine >/dev/null
    for attempt in {1..30}; do
        docker exec "$project-db" pg_isready -U fixture -d notifications >/dev/null 2>&1 && break
        sleep 1
    done
    docker exec "$project-db" pg_isready -U fixture -d notifications >/dev/null
    fixture=postgres://fixture:local-ci-fixture@postgres:5432
    run_step Go go_container --network "$project" \
        --env "BBHYPER_TEST_NOTIFICATIONS_DB=$fixture/notifications?sslmode=disable" \
        --env "BBHYPER_TEST_RESOURCE_ALERTS_DB=$fixture/postgres?sslmode=disable" \
        --env "BBHYPER_TEST_VM_POWER_DB=$fixture/postgres?sslmode=disable" \
        --env "BBHYPER_TEST_UPDATE_DB=$fixture/postgres?sslmode=disable" \
        --env "BBHYPER_TEST_ISO_DB=$fixture/postgres?sslmode=disable" \
        --env "BBHYPER_TEST_BACKUP_DB=$fixture/postgres?sslmode=disable" \
        golang:1.27.4-bookworm sh -eu -c '
            unformatted=$(gofmt -l backend compute-engine network-engine update-engine migrations)
            if [ -n "$unformatted" ]; then printf "%s\n" "$unformatted"; exit 1; fi
            go mod download
            go mod verify
            go test ./...
            go vet ./...
            go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
        '
    run_step Web docker run --rm --workdir /src/frontend \
        --mount "type=bind,src=$source_dir/frontend,dst=/src/frontend" \
        node:24-bookworm-slim sh -eu -c 'npm ci && npm audit && npm run build'
)

compose() (
    set -euo pipefail
    export COMPOSE_PROJECT_NAME="bbhyper-actions-$project_id"
    export BBHYPER_PUBLIC_ORIGIN=https://127.0.0.1:38443
    export BBHYPER_PORT=38443 BBHYPER_LISTEN_ADDRESS=127.0.0.1
    local docker_compose=(docker compose --env-file .bbhyper/compose.env -f compose.yaml -f tests/compose.local-node.yaml)
    trap 'if [[ -f .bbhyper/compose.env ]]; then "${docker_compose[@]}" down --volumes; fi' EXIT
    bash -n scripts/install.sh
    bash scripts/install.sh --prepare-only
    sha256sum .bbhyper/{bootstrap-token,master-key,postgres-password,redis-password} > "$tmp/setup.sha256"
    bash scripts/install.sh --prepare-only
    sha256sum --status -c "$tmp/setup.sha256"
    bash scripts/install.sh
    bash tests/local_node_credentials.sh
    "${docker_compose[@]}" up -d --build --wait --wait-timeout 90
    "${docker_compose[@]}" stop local-node
    python3 tests/deployment_smoke.py --expect-local-node-unavailable
    "${docker_compose[@]}" start local-node
    python3 tests/deployment_smoke.py --expect-local-node --expect-vm-unsupported --expect-iso-queue \
        --expect-notifications --monitoring-token-file "$tmp/monitoring-token"
    python3 tests/monitoring_smoke.py "$tmp/monitoring-token"
    "${docker_compose[@]}" stop local-node api
    "${docker_compose[@]}" restart postgres redis
    "${docker_compose[@]}" up -d --wait --wait-timeout 90
    python3 tests/deployment_smoke.py --expect-initialized
)

backup() {
    run_step 'Backup-værktøjer' go_container --env CGO_ENABLED=0 golang:1.27.4-bookworm sh -eu -c '
        go test -buildvcs=false -c -o /output/backup-recovery.test ./compute-engine
        go test -buildvcs=false -c -o /output/backup-catalog.test ./backup-engine
        go build -buildvcs=false -o /output/bbhyper-compute ./backend/cmd/bbhyper-compute
    '
    run_step 'Gendannelse og SFTP' docker run --rm --privileged --ulimit nofile=65536:65536 \
        --mount "type=bind,src=$build,dst=/tools,readonly" \
        --mount "type=bind,src=$source_dir/tests,dst=/tests,readonly" \
        --env DEBIAN_FRONTEND=noninteractive --env BBHYPER_TEST_BACKUP_FILES=1 \
        --env BBHYPER_TEST_BACKUP_COMPUTE=/tools/bbhyper-compute debian:13-slim bash -euc '
            apt-get update -qq
            apt-get install -y --no-install-recommends bubblewrap guestfish libguestfs-xfs linux-image-amd64 \
                busybox-static cpio grub-pc-bin openssh-sftp-server qemu-guest-agent xorriso zstd > /tmp/apt.log 2>&1 || {
                    tail -80 /tmp/apt.log
                    exit 1
                }
            bash /tests/build-restore-check-guest.sh /tmp/restore-guest.iso
            BBHYPER_TEST_RESTORE_GUEST=/tmp/restore-guest.iso \
                /tools/backup-recovery.test -test.v -test.run "^TestNativeRestoreHealthCheck$" -test.timeout 4m
            /tools/backup-recovery.test -test.v -test.run "^TestNativeBackupFileRecovery(Filesystems)?$" -test.timeout 5m
            BBHYPER_TEST_MANAGED_BACKUP=1 /tools/backup-catalog.test -test.v -test.run "^TestNativeManagedBackup(Catalog|Copy)$"
            BBHYPER_TEST_SFTP_SERVER=/usr/lib/openssh/sftp-server \
                /tools/backup-catalog.test -test.v -test.run "^TestNativeManagedSFTPBackup$" -test.timeout 1m
        '
}

native() {
    local iso="$build/image/BBHyper-amd64.iso" qemu="$build/appliance/bbhyper-qemu.test"
    local guest="$build/console-guest-debian.iso" disk_guest="$build/disk-io-guest.iso"
    local registry=022b2ad17b393895d1d1657c193f42e9779ff6fb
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
    # WSL's host kernel does not exist in /boot as a Linux guest kernel.
    run_step 'Byg kompatibel gæst' bash tests/build-console-guest.sh "$guest" "$iso"
    run_step 'Grafisk gæst, ACPI og diskvækst' env BBHYPER_TEST_GUEST_ACPI=1 BBHYPER_TEST_DISK_RESIZE=1 \
        BBHYPER_TEST_GRAPHICAL_ISO="$guest" "$qemu" -test.v -test.run '^TestNativeGraphicalGuest$'
    run_step 'Byg gæst til disk-I/O' env BBHYPER_TEST_DISK_LIMITS=1 bash tests/build-console-guest.sh "$disk_guest" "$iso"
    run_step 'Disk-I/O og tynd allokering' env BBHYPER_TEST_DISK_IO_ISO="$disk_guest" \
        "$qemu" -test.v -test.run '^TestNative(DiskLimits|ThinSystemDisk)$'
    local install=(bash tests/iso_install_smoke.sh "$iso" "$build/appliance/bbhyper-media.test" \
        "$build/appliance/bbhyper-console.test" "$guest")
    local raid=(bash tests/iso_raid_install_smoke.sh "$iso")
    local memory disk install_pid bios_pid result=0
    memory=$(awk '$1 == "MemAvailable:" {print $2; exit}' /proc/meminfo)
    disk=$(df -Pk -- /mnt/c | awk 'NR == 2 {print $4}')
    if (( $(nproc) >= 4 && memory >= 7 * 1024 * 1024 && disk >= 14 * 1024 * 1024 )); then
        run_step Offlineinstallation "${install[@]}" > "$tmp/install.log" 2>&1 & install_pid=$!
        run_step 'BIOS RAID 1' "${raid[@]}" bios > "$tmp/bios.log" 2>&1 & bios_pid=$!
        wait "$install_pid" || result=1
        wait "$bios_pid" || result=1
        cat -- "$tmp/install.log" "$tmp/bios.log"
        run_step 'UEFI RAID 1' "${raid[@]}" uefi || result=1
    else
        run_step Offlineinstallation "${install[@]}" || result=1
        run_step 'BIOS og UEFI RAID 1' "${raid[@]}" both || result=1
    fi
    return "$result"
}

case "$suite" in
    quality) quality ;;
    compose) compose ;;
    backup) test -c /dev/kvm; backup ;;
    native)
        test -c /dev/kvm
        for program in cc xorriso grub-mkrescue qemu-system-x86_64; do command -v "$program" >/dev/null; done
        native
        ;;
    *) printf 'Ukendt testpakke: %s\n' "$suite" >&2; exit 2 ;;
esac

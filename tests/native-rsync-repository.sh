#!/bin/bash
set -euo pipefail

test_bin=$(realpath -- "$1")
test -x "$test_bin"
work=$(mktemp -d)
pid=
cleanup() {
    if [[ -n $pid ]]; then
        kill "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
    fi
    rm -rf -- "$work"
}
trap cleanup EXIT
chmod 0711 "$work"
ssh-keygen -q -t ed25519 -N '' -f "$work/host"
ssh-keygen -q -t ed25519 -N '' -f "$work/client"
login_password="fixture$(openssl rand -hex 12)"
useradd -U -u 64031 -d "$work/home" -s /bin/sh fixture-backup
printf 'fixture-backup:%s\n' "$login_password" | chpasswd
install -d -m 0700 -o fixture-backup -g fixture-backup "$work/home" "$work/home/.ssh" "$work/backup 'data"
install -m 0600 -o fixture-backup -g fixture-backup "$work/client.pub" "$work/home/.ssh/authorized_keys"
install -d -m 0755 /run/sshd
port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
cat > "$work/sshd.conf" <<CONFIG
Port $port
ListenAddress 127.0.0.1
HostKey $work/host
PidFile $work/sshd.pid
PasswordAuthentication yes
PubkeyAuthentication yes
UsePAM no
PermitRootLogin no
StrictModes yes
AllowUsers fixture-backup
CONFIG
setsid /usr/sbin/sshd -D -e -f "$work/sshd.conf" > "$work/server.log" 2>&1 &
pid=$!
for attempt in {1..30}; do
    if (</dev/tcp/127.0.0.1/"$port") 2>/dev/null; then break; fi
    if ! kill -0 "$pid" 2>/dev/null || (( attempt == 30 )); then
        cat "$work/server.log" >&2
        exit 1
    fi
    sleep .1
done
fingerprint=$(ssh-keygen -lf "$work/host.pub" | awk '{print $2}')
if ! env BBHYPER_TEST_RSYNC_PORT="$port" BBHYPER_TEST_RSYNC_KEY="$work/client" \
    BBHYPER_TEST_RSYNC_DIRECTORY="$work/backup 'data" BBHYPER_TEST_RSYNC_FINGERPRINT="$fingerprint" \
    BBHYPER_TEST_RSYNC_PASSWORD="$login_password" \
    "$test_bin" -test.v -test.run '^TestNativeRsyncRepository$' -test.timeout 2m | tee "$work/test.log"; then
    tail -n 40 "$work/server.log" >&2
    exit 1
fi
grep -Fq -- '--- PASS: TestNativeRsyncRepository' "$work/test.log"
echo BBHYPER_NATIVE_RSYNC_REPOSITORY_OK

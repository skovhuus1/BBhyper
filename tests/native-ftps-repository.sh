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
login_password="fixture:$(openssl rand -hex 12)"
hash=$(printf '%s\n' "$login_password" | openssl passwd -6 -stdin)
openssl req -new -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=BBHyper FTPS fixture' \
    -addext 'subjectAltName=IP:127.0.0.1' -out "$work/ca.pem" -keyout "$work/ca.key" >/dev/null 2>&1
chmod 0600 "$work/ca.key"

check_mode() {
    local mode=$1 overwrite=$2
    local suite="$work/$mode-$overwrite"
    local port
    port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
    install -d -m 0755 "$suite" "$suite/home"
    install -d -m 0700 -o 64031 -g 64031 "$suite/home/backup data"
    (umask 077; printf 'fixture-backup:%s:64031:64031:Backup Fixture:%s:/bin/sh\n' "$hash" "$suite/home" > "$suite/passwd")
    (umask 077; printf 'fixture-backup:x:64031:fixture-backup\n' > "$suite/group")
    cat > "$suite/proftpd.conf" <<CONFIG
ModulePath /usr/lib/proftpd
LoadModule mod_ls.c
LoadModule mod_xfer.c
LoadModule mod_tls.c
ServerName "BBHyper FTPS fixture"
ServerType standalone
DefaultAddress 127.0.0.1
SocketBindTight on
UseIPv6 off
UseReverseDNS off
Port $port
User nobody
Group nogroup
PidFile $suite/proftpd.pid
ScoreboardFile $suite/scoreboard
SystemLog $suite/server.log
TransferLog none
AuthOrder mod_auth_file.c
AuthUserFile $suite/passwd
AuthGroupFile $suite/group
RequireValidShell off
DefaultRoot ~
AllowOverwrite $overwrite
AllowOverride off
PassivePorts 49160 49220
Umask 077
TLSEngine on
TLSLog $suite/tls.log
TLSRequired on
TLSProtocol TLSv1.2 TLSv1.3
TLSRSACertificateFile $work/ca.pem
TLSRSACertificateKeyFile $work/ca.key
CONFIG
    if [[ $mode == implicit ]]; then
        printf 'TLSOptions UseImplicitSSL\n' >> "$suite/proftpd.conf"
    fi
    setsid /usr/sbin/proftpd -n -c "$suite/proftpd.conf" > "$suite/startup.log" 2>&1 &
    pid=$!
    for attempt in {1..30}; do
        if (</dev/tcp/127.0.0.1/"$port") 2>/dev/null; then break; fi
        if ! kill -0 "$pid" 2>/dev/null || (( attempt == 30 )); then
            cat "$suite/startup.log" >&2
            exit 1
        fi
        sleep .1
    done
    if ! env BBHYPER_TEST_FTPS_PORT="$port" BBHYPER_TEST_FTPS_CA="$work/ca.pem" \
        BBHYPER_TEST_FTPS_MODE="$mode" BBHYPER_TEST_FTPS_DIRECTORY="$suite/home/backup data" \
        BBHYPER_TEST_FTPS_PASSWORD="$login_password" BBHYPER_TEST_FTPS_OVERWRITE="$overwrite" \
        "$test_bin" -test.v -test.run '^TestNativeFTPSRepository$' -test.timeout 2m | tee "$suite/test.log"; then
        tail -n 40 "$suite/server.log" "$suite/tls.log" >&2
        exit 1
    fi
    grep -Fq -- '--- PASS: TestNativeFTPSRepository' "$suite/test.log"
    kill "$pid"
    wait "$pid" || true
    pid=
    printf 'BBHYPER_NATIVE_FTPS_REPOSITORY_OK mode=%s overwrite=%s\n' "$mode" "$overwrite"
}

check_mode explicit off
check_mode implicit off
check_mode explicit on

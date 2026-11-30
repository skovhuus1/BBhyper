#!/usr/bin/env bash
set -euo pipefail
umask 077

err() { printf '%s\n' "$*" >&2; exit 1; }

prepare_only=false
case "${1:-}" in
    '') ;;
    --prepare-only) prepare_only=true ;;
    -h|--help)
        printf '%s\n' 'Brug bash scripts/install.sh [--prepare-only]' \
            'BBHYPER_PUBLIC_ORIGIN, BBHYPER_LISTEN_ADDRESS og BBHYPER_PORT styrer HTTPS-adressen.' \
            'BBHYPER_TLS_CERT og BBHYPER_TLS_KEY angiver et eksisterende certifikat og dets private nøgle.'
        exit 0 ;;
    *) err 'Ukendt argument. Se --help.' ;;
esac
[[ $# -le 1 ]] || err 'For mange argumenter. Se --help.'

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)
cd -- "$root"
state="$root/.bbhyper"
created=false
[[ ! -L "$state" ]] || err 'Installationsmappen må ikke være et symbolsk link.'
if ! $prepare_only; then
    command -v docker >/dev/null || err 'Docker med Compose-plugin er påkrævet.'
    docker compose version >/dev/null
fi

if [[ ! -e "$state" ]]; then
    command -v openssl >/dev/null || err 'OpenSSL er påkrævet for at oprette installationsnøgler.'
    origin=${BBHYPER_PUBLIC_ORIGIN:-https://localhost:8443}
    origin=${origin,,}
    [[ "$origin" =~ ^https://([a-z0-9]([a-z0-9.-]*[a-z0-9])?)(:([0-9]{1,5}))?$ ]] ||
        err 'Angiv BBHYPER_PUBLIC_ORIGIN som https://værtsnavn eller https://værtsnavn:port.'
    host=${BASH_REMATCH[1]}
    origin_port=${BASH_REMATCH[4]:-443}
    address=${BBHYPER_LISTEN_ADDRESS:-127.0.0.1}
    port=${BBHYPER_PORT:-$origin_port}
    [[ "$address" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || err 'BBHYPER_LISTEN_ADDRESS skal være en IPv4-adresse.'
    IFS=. read -r -a octets <<< "$address"
    for octet in "${octets[@]}"; do
        (( 10#$octet <= 255 )) || err 'BBHYPER_LISTEN_ADDRESS er ugyldig.'
    done
    for listen_port in "$port" "$origin_port"; do
        [[ "$listen_port" =~ ^[0-9]{1,5}$ ]] || err 'Portnummeret skal være numerisk.'
        (( 10#$listen_port >= 1 && 10#$listen_port <= 65535 )) || err 'Portnummeret er uden for intervallet 1–65535.'
    done
    port=$((10#$port))
    origin_port=$((10#$origin_port))
    origin="https://$host"
    if (( origin_port != 443 )); then origin+=":$origin_port"; fi
    cert=${BBHYPER_TLS_CERT:-}
    key=${BBHYPER_TLS_KEY:-}

    pending=$(mktemp -d "$root/.bbhyper-init.XXXXXX")
    cleanup() {
        rm -f -- "$pending/postgres-password" "$pending/postgres-dsn" "$pending/redis-password" \
            "$pending/redis-url" "$pending/redis.conf" "$pending/bootstrap-token" "$pending/master-key" \
            "$pending/tls.crt" "$pending/tls.key" "$pending/compose.env"
        rmdir -- "$pending" 2>/dev/null || true
    }
    trap cleanup EXIT

    if [[ -n "$cert" || -n "$key" ]]; then
        [[ -n "$cert" && -r "$cert" && -n "$key" && -r "$key" ]] ||
            err 'Angiv både BBHYPER_TLS_CERT og BBHYPER_TLS_KEY som læsbare filer.'
        cp -- "$cert" "$pending/tls.crt"
        cp -- "$key" "$pending/tls.key"
    else
        [[ "$address" == 127.0.0.1 && ( "$host" == localhost || "$host" == 127.0.0.1 ) ]] ||
            err 'En installation til andre klienter kræver eget TLS-certifikat og nøgle.'
        openssl req -x509 -newkey rsa:3072 -nodes -days 365 -sha256 -subj '/CN=localhost' \
            -addext 'subjectAltName=DNS:localhost,IP:127.0.0.1' \
            -keyout "$pending/tls.key" -out "$pending/tls.crt" 2>/dev/null ||
            err 'OpenSSL kunne ikke oprette det lokale certifikat.'
    fi
    if [[ "$host" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]; then
        host_check=(-verify_ip "$host")
    else
        host_check=(-verify_hostname "$host")
    fi
    openssl verify -partial_chain -trusted "$pending/tls.crt" "${host_check[@]}" "$pending/tls.crt" >/dev/null 2>&1 ||
        err 'TLS-certifikatet matcher ikke adressen eller er udløbet.'
    certificate_key=$(openssl x509 -in "$pending/tls.crt" -noout -pubkey) || err 'TLS-certifikatet kan ikke læses.'
    private_key=$(openssl pkey -in "$pending/tls.key" -passin pass: -pubout) || err 'TLS-nøglen kan ikke læses.'
    [[ "$certificate_key" == "$private_key" ]] || err 'TLS-certifikat og nøgle passer ikke sammen.'

    postgres_password=$(openssl rand -hex 32)
    redis_password=$(openssl rand -hex 32)
    printf '%s\n' "$postgres_password" > "$pending/postgres-password"
    printf 'postgresql://bbhyper:%s@postgres:5432/bbhyper?sslmode=disable\n' "$postgres_password" > "$pending/postgres-dsn"
    printf '%s\n' "$redis_password" > "$pending/redis-password"
    printf 'redis://:%s@redis:6379/0\n' "$redis_password" > "$pending/redis-url"
    printf 'bind 0.0.0.0\nprotected-mode yes\nrequirepass %s\nappendonly yes\nappendfsync everysec\ndir /data\n' \
        "$redis_password" > "$pending/redis.conf"
    openssl rand -hex 32 > "$pending/bootstrap-token"
    openssl rand -base64 32 > "$pending/master-key"
    printf 'BBHYPER_PUBLIC_ORIGIN=%s\nBBHYPER_LISTEN_ADDRESS=%s\nBBHYPER_PORT=%s\n' \
        "$origin" "$address" "$port" > "$pending/compose.env"
    chmod 0700 "$pending"
    chmod 0444 "$pending/"{postgres-password,postgres-dsn,redis-password,redis-url,redis.conf,bootstrap-token,master-key,tls.crt}
    chmod 0600 "$pending/"{tls.key,compose.env}
    mv -T -n -- "$pending" "$state"
    [[ ! -d "$pending" ]] || err 'En anden installation har allerede oprettet tilstanden.'
    trap - EXIT
    created=true
fi

for filename in postgres-password postgres-dsn redis-password redis-url redis.conf bootstrap-token master-key tls.crt tls.key compose.env; do
    [[ -s "$state/$filename" && -f "$state/$filename" ]] || err "Installationsfilen $filename mangler i .bbhyper."
done

if ! $created; then
    for name in BBHYPER_PUBLIC_ORIGIN BBHYPER_LISTEN_ADDRESS BBHYPER_PORT; do
        if [[ -n "${!name:-}" ]] && ! grep -Fxq -- "$name=${!name}" "$state/compose.env"; then
            err "Installationen er allerede klargjort med en anden værdi for $name i .bbhyper/compose.env."
        fi
    done
fi
unset BBHYPER_PUBLIC_ORIGIN BBHYPER_LISTEN_ADDRESS BBHYPER_PORT

if ! $prepare_only; then
    docker compose --env-file "$state/compose.env" config --quiet
    docker compose --env-file "$state/compose.env" up --build -d --wait --wait-timeout 180
fi
origin=$(sed -n 's/^BBHYPER_PUBLIC_ORIGIN=//p' "$state/compose.env")
printf 'BBhyper %s\n' "$origin"
printf 'Installationstokenet findes i %s\n' "$state/bootstrap-token"

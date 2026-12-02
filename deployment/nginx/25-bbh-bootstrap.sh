#!/bin/sh
set -eu
umask 077

token=
if [ "${BBHYPER_LISTEN_ADDRESS:-127.0.0.1}" = 127.0.0.1 ] && [ -r /run/secrets/bootstrap_token ]; then
    token=$(cat /run/secrets/bootstrap_token)
    if [ "${#token}" -lt 32 ] || [ "${#token}" -gt 128 ]; then exit 1; fi
    case "$token" in *[!a-zA-Z0-9+/=]*) exit 1 ;; esac
fi
printf 'set $bbhyper_setup_token "%s";\n' "$token" > /etc/nginx/bbhyper/setup-token.conf

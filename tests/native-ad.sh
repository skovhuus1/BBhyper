#!/bin/bash
set -euo pipefail
umask 077
work=$(mktemp -d)
name=bbh-ad-$$
trap 'docker rm -f "$name" >/dev/null 2>&1 || true; rm -rf "$work"' EXIT
export BBHYPER_TEST_LDAP_CA="$work/ca.pem"
export BBHYPER_TEST_LDAP_PASSWORD
BBHYPER_TEST_LDAP_PASSWORD="Bb1!$(openssl rand -hex 21)"
printf '%s' "$BBHYPER_TEST_LDAP_PASSWORD" >"$work/password"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=dc.example.test \
 -addext subjectAltName=IP:127.0.0.1,DNS:dc.example.test \
 -keyout "$work/key.pem" -out "$BBHYPER_TEST_LDAP_CA" 2>/dev/null
docker run -d --name "$name" --hostname dc -p 127.0.0.1:1637:636 -v "$work:/fixture:ro" debian:13-slim bash -euc '
 export DEBIAN_FRONTEND=noninteractive
 apt-get update -qq
 apt-get install -y --no-install-recommends samba-ad-dc samba-ad-provision samba-common-bin winbind
 mv /etc/samba/smb.conf /etc/samba/fixture.orig
 pass=$(cat /fixture/password)
 samba-tool domain provision --realm=EXAMPLE.TEST --domain=EXAMPLE --server-role=dc --dns-backend=SAMBA_INTERNAL --adminpass="$pass" --option="posix:eadb = /var/lib/samba/eadb.tdb"
 install -m 600 /fixture/key.pem /var/lib/samba/private/fixture.pem
 sed -i "/^\[global\]/a\ tls enabled = yes\n tls keyfile = /var/lib/samba/private/fixture.pem\n tls certfile = /fixture/ca.pem\n tls cafile = /fixture/ca.pem" /etc/samba/smb.conf
 for user in adone adtwo; do
   samba-tool user create "$user" "$pass" --mail-address="$user@example.test"
 done
 samba-tool group add bbhoperators
 samba-tool group addmembers bbhoperators adone
 exec samba -i --no-process-group
'
for i in {1..180}; do
  if LDAPTLS_CACERT="$work/ca.pem" ldapsearch -x -H ldaps://127.0.0.1:1637 -s base -b "" defaultNamingContext 2>/dev/null | grep -qi 'defaultNamingContext: DC=example,DC=test'; then break; fi
  if [[ $i == 180 || $(docker inspect -f '{{.State.Running}}' "$name") != true ]]; then docker logs "$name" 2>&1 | tail -50; exit 1; fi
  sleep 1
done
BBHYPER_TEST_DIRECTORY_DB="$BBHYPER_TEST_BACKUP_DB" BBHYPER_TEST_AD=1 go test -count=1 -v ./backend/auth -run '^TestDirectoryLDAPS$'

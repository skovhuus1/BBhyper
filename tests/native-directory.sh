#!/bin/bash
set -euo pipefail
umask 077
work=$(mktemp -d)
name=bbh-ldap-$$
trap 'docker rm -f "$name" >/dev/null 2>&1 || true; rm -rf "$work"' EXIT
mkdir "$work/db"
export BBHYPER_TEST_LDAP_CA="$work/ca.pem"
export BBHYPER_TEST_LDAP_PASSWORD
BBHYPER_TEST_LDAP_PASSWORD=$(openssl rand -hex 24)
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 \
  -subj /CN=localhost -addext subjectAltName=IP:127.0.0.1 \
  -keyout "$work/key.pem" -out "$BBHYPER_TEST_LDAP_CA"
cat > "$work/slapd.conf" <<EOF
include /etc/ldap/schema/core.schema
include /etc/ldap/schema/cosine.schema
include /etc/ldap/schema/inetorgperson.schema
pidfile $work/pid
argsfile $work/args
modulepath /usr/lib/ldap
moduleload back_mdb
TLSCertificateFile $work/ca.pem
TLSCertificateKeyFile $work/key.pem
database mdb
suffix "dc=example,dc=test"
rootdn "cn=manager,dc=example,dc=test"
rootpw $BBHYPER_TEST_LDAP_PASSWORD
directory $work/db
EOF
cat > "$work/users.ldif" <<EOF
dn: dc=example,dc=test
objectClass: domain
dc: example

dn: cn=one,dc=example,dc=test
objectClass: inetOrgPerson
cn: one
sn: one
mail: one@example.test
userPassword: $BBHYPER_TEST_LDAP_PASSWORD

dn: cn=two,dc=example,dc=test
objectClass: inetOrgPerson
cn: two
sn: two
mail: two@example.test
userPassword: $BBHYPER_TEST_LDAP_PASSWORD

dn: cn=operators,dc=example,dc=test
objectClass: groupOfNames
cn: operators
member: cn=one,dc=example,dc=test
EOF
docker run -d --name "$name" --network host -v "$work:$work" -e WORK="$work" debian:13-slim bash -euc '
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y --no-install-recommends slapd
  chown "$(stat -c %u:%g "$WORK")" "$WORK/db"
  slapadd -f "$WORK/slapd.conf" -l "$WORK/users.ldif"
  chown -R "$(stat -c %u:%g "$WORK")" "$WORK/db"
  exec slapd -f "$WORK/slapd.conf" -h ldaps://127.0.0.1:1636 -d 256
'
for i in {1..120}; do
  if LDAPTLS_CACERT="$work/ca.pem" ldapwhoami -x -H ldaps://127.0.0.1:1636 2>/dev/null; then break; fi
  if [[ $i == 120 || $(docker inspect -f '{{.State.Running}}' "$name") != true ]]; then docker logs "$name"; exit 1; fi
  sleep 1
done
BBHYPER_TEST_DIRECTORY_DB="$BBHYPER_TEST_BACKUP_DB" go test -count=1 -v ./backend/auth -run '^TestDirectory'

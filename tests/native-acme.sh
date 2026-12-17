#!/bin/bash
set -euo pipefail

if [[ $0 != /fixture.sh ]]; then
    work=$(mktemp -d)
    trap 'rm -rf -- "$work"' EXIT
    module=github.com/letsencrypt/pebble/v2@v2.7.0
    go mod download -json "$module" > "$work/info"
    grep -Fq '"Sum": "h1:3fqfs8+5lUooQSqZtXtYB4Jd+TPsQXBPaS8TBXOSzpY="' "$work/info"
    CGO_ENABLED=0 GOBIN="$work" go install github.com/letsencrypt/pebble/v2/cmd/pebble@v2.7.0
    CGO_ENABLED=0 go build -o "$work/bbhyper-compute" ./backend/cmd/bbhyper-compute
    CGO_ENABLED=0 go test -c -o "$work/panel.test" ./backend/api
    docker build -t bbh-acme-test - <<'DOCKER'
FROM debian:13-slim
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends nginx certbot openssl curl ca-certificates systemd postgresql
DOCKER
    docker run --rm --network none --add-host panel.example.test:127.0.0.1 \
      -v "$work:/bin-test:ro" -v "$(go env GOMODCACHE)/$module/test:/test:ro" \
      -v "$PWD/host-os/rootfs/etc/bbhyper:/configs:ro" -v "$PWD/$0:/fixture.sh:ro" \
      bbh-acme-test bash /fixture.sh
    exit
fi
cd /
install -d /etc/bbhyper /var/lib/bbhyper/credentials
cp /configs/{nginx,proxy}.conf /etc/bbhyper/
echo "listen 127.0.0.1:443 ssl;" >/etc/bbhyper/listener.conf
touch /etc/bbhyper/setup-token.conf
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
  -subj /CN=127.0.0.1 -keyout /var/lib/bbhyper/credentials/tls.key -out /var/lib/bbhyper/credentials/tls.crt
cat >/usr/local/bin/systemctl <<'SH'
#!/bin/bash
case "$*" in
    "daemon-reload"|"enable --now bbh-acme.timer") exit 0 ;;
    "reload bbh-web.service") ;;
    *) exit 1 ;;
esac
exec nginx -c /etc/bbhyper/nginx.conf -s reload
SH
chmod +x /usr/local/bin/systemctl
pg_ctlcluster --skip-systemctl-redirect 17 main start
# The compute command intentionally runs with a system-only PATH.
ln -sf /usr/local/bin/systemctl /usr/bin/systemctl
nginx -c /etc/bbhyper/nginx.conf
sed 's/"httpPort": 5002/"httpPort": 80/' /test/config/pebble-config.json >/pebble.json
PEBBLE_VA_NOSLEEP=1 PEBBLE_WFE_NONCEREJECT=0 /bin-test/pebble -config /pebble.json &
cp /test/certs/pebble.minica.pem /usr/local/share/ca-certificates/pebble.crt
curl --cacert /test/certs/pebble.minica.pem --retry 10 --retry-connrefused -fsS \
  https://localhost:15000/roots/0 >/usr/local/share/ca-certificates/issuer.crt
update-ca-certificates
echo panel.example.test >/etc/bbhyper/acme-domain
echo '{"directory":"https://localhost:14000/dir","email":"ops@example.org","agree_tos":true}' >/etc/bbhyper/acme.json
root=/var/lib/bbhyper/web-acme
renew(){ /bin-test/bbhyper-compute web-acme renew; }
install -D /bin-test/bbhyper-compute /usr/lib/bbhyper/bbhyper-compute
/bin-test/bbhyper-compute web-acme enable
systemd-analyze verify /etc/systemd/system/bbh-acme.{service,timer}
calendar=$(sed -n 's/^OnCalendar=//p' /etc/systemd/system/bbh-acme.timer)
systemd-analyze calendar "$calendar" --iterations=2
grep -Fxq 'ExecStart=/usr/lib/bbhyper/bbhyper-compute web-acme renew' /etc/systemd/system/bbh-acme.service
first=$(readlink "$root/current")
cp "$first/cert.pem" /first.crt
# Keep an authenticated HTTP request in flight across the graceful reload.
install -m 0755 /bin-test/panel.test /tmp/panel.test
runuser -u postgres -- env BBHYPER_TEST_ACME_CONTAINER=1 BBHYPER_TEST_BACKUP_DB='postgres:///postgres?host=/var/run/postgresql' /tmp/panel.test -test.v -test.run '^TestLocalAccountDirectory$' -test.timeout 4m &
panel=$!
for i in {1..300}; do test ! -f /tmp/session-ready || break; sleep .1; done
test -f /tmp/session-ready
curl --retry 5 --retry-connrefused -fsS -b session=fixture https://panel.example.test/health/test >/response &
request=$!
for i in {1..100}; do test ! -f /tmp/request-started || break; sleep .1; done
test -f /tmp/request-started
sed -i '1i renew_before_expiry = 120 days' "$root/config/renewal/panel.example.test.conf"
/usr/lib/bbhyper/bbhyper-compute web-acme renew
touch /finish
wait "$request"
grep -q 'session preserved' /response
second=$(readlink "$root/current")
test "$first" != "$second"
! cmp -s /first.crt "$second/cert.pem" || exit 1
/bin-test/bbhyper-compute web-acme refresh
# Force a candidate reload to fail once. The second reload must use the previous pair.
sed -i '2i if [[ -e /fail-reload ]]; then rm /fail-reload; exit 1; fi' /usr/local/bin/systemctl
touch /fail-reload
sed -i '/^renew_before_expiry/d' "$root/config/renewal/panel.example.test.conf"
sed -i '1i renew_before_expiry = 120 days' "$root/config/renewal/panel.example.test.conf"
if renew; then exit 1; fi
test ! -f /fail-reload
test "$second" = "$(readlink "$root/current")"
curl -fsS -b session=fixture https://panel.example.test/health/test | grep -q 'session preserved'
echo '{"directory":"https://localhost:14001/dir","email":"ops@example.org","agree_tos":true}' >/etc/bbhyper/acme.json
if renew; then exit 1; fi
test "$second" = "$(readlink "$root/current")"
curl -fsS -b session=fixture https://panel.example.test/health/test | grep -q 'session preserved'
openssl s_client -connect 127.0.0.1:443 -noservername </dev/null 2>/dev/null | openssl x509 -out /ip.crt
cmp /ip.crt /var/lib/bbhyper/credentials/tls.crt
touch /complete
wait "$panel"
echo BBHYPER_ACME_RENEWAL_OK

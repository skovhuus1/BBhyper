package notifications

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/migrations"
)

func TestNotificationLifecycle(t *testing.T) {
	dsn := os.Getenv("BBHYPER_TEST_NOTIFICATIONS_DB")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, dsn)
	must(err)
	defer db.Close()
	must(migrations.Apply(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil))))
	exec := func(sql string, args ...any) { t.Helper(); _, err := db.Exec(ctx, sql, args...); must(err) }
	id := func(sql string, args ...any) string {
		t.Helper()
		var id string
		must(db.QueryRow(ctx, sql, args...).Scan(&id))
		return id
	}
	org := id("INSERT INTO organizations (name) VALUES ('notification lab') RETURNING id::text")
	foreign := id("INSERT INTO organizations (name) VALUES ('separate organization') RETURNING id::text")
	actor := auth.User{OrganizationID: org, ID: id("INSERT INTO users (organization_id,email,password_hash) VALUES ($1,'notification-fixture@example.org','test') RETURNING id::text", org)}
	other := auth.User{OrganizationID: foreign, ID: id("INSERT INTO users (organization_id,email,password_hash) VALUES ($1,'foreign-notification@example.org','test') RETURNING id::text", foreign)}
	site := id("INSERT INTO datacenters (organization_id,name) VALUES ($1,'lab') RETURNING id::text", org)
	host := id(`INSERT INTO host_connections (organization_id,datacenter_id,agent_id,name,endpoint,
		hostname,version,kernel,capabilities,status,last_attempt,last_contact)
		VALUES ($1,$2,gen_random_uuid(),'Test host','https://fixture.invalid','fixture','1','6.12','{}','reachable',now(),now()) RETURNING id::text`, org, site)
	vault, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	must(err)
	service := New(db, vault, "")

	const signingKey = "fixture-secret"
	var messages = make(chan string, 2)
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		var payload event
		mac := hmac.New(sha256.New, []byte(signingKey))
		_, _ = mac.Write(body)
		if err != nil || json.Unmarshal(body, &payload) != nil || payload.Source != "Test host" || payload.Kind != "host.unreachable" ||
			r.Method != http.MethodPost || r.URL.Path != "/signed" ||
			r.Header.Get("X-BBHyper-Signature-256") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
			t.Error("receiver did not get the expected signed alert")
		}
		messages <- r.Header.Get("Idempotency-Key")
		if len(messages) == 1 {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()
	override := receiver.Client().Transport.(*http.Transport).Clone()
	override.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, receiver.Listener.Addr().String())
	}
	override.TLSClientConfig.ServerName = "127.0.0.1"
	service.transport.webhook.Transport = override
	must(service.AddChannel(ctx, actor, ChannelInput{Name: "Generic webhook", Kind: "webhook", URL: "https://fixture.example.org/signed", SigningKey: signingKey}))
	if err := service.AddChannel(ctx, actor, ChannelInput{Name: "generic webhook", Kind: "webhook", URL: "https://other.invalid"}); !errors.Is(err, ErrNameUsed) {
		t.Fatalf("duplicate channel name: %v", err)
	}
	channels, err := service.ListChannels(ctx, org)
	must(err)
	if len(channels) != 1 {
		t.Fatalf("channels: %v", channels)
	}
	channel := channels[0].ID
	envelope := id("SELECT encode(settings,'hex') FROM notification_channels WHERE id=$1", channel)
	if strings.Contains(envelope, hex.EncodeToString([]byte(signingKey))) {
		t.Fatal("notification signing key was stored in clear text")
	}

	assertEmpty := func(s *Service) {
		t.Helper()
		_, err := s.claim(ctx)
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("expected no delivery, got %v", err)
		}
	}
	list := func(org string, history bool) []Alert {
		t.Helper()
		items, _, err := service.ListAlerts(ctx, org, "", history)
		must(err)
		return items
	}
	must(service.AddMaintenance(ctx, actor, MaintenanceInput{HostID: host, Reason: "lab work", Minutes: 30}))
	if err := service.AddMaintenance(ctx, other, MaintenanceInput{HostID: host, Reason: "out of scope", Minutes: 30}); !errors.Is(err, ErrMissing) {
		t.Fatalf("foreign maintenance was allowed: %v", err)
	}
	for range 2 {
		exec("UPDATE host_connections SET status='unreachable' WHERE id=$1", host)
	}
	open := list(org, false)
	if len(open) != 1 || open[0].Observations != 2 || !open[0].Suppressed || open[0].Pending != 1 || open[0].Severity != "critical" {
		t.Fatalf("deduplication and maintenance: %+v", open)
	}
	assertEmpty(service)
	windows, err := service.ListMaintenance(ctx, org)
	must(err)
	if len(windows) != 1 || len(list(foreign, false)) != 0 {
		t.Fatal("organization scopes mixed")
	}
	must(service.CancelMaintenance(ctx, actor, windows[0].ID))

	first, err := service.claim(ctx)
	must(err)
	if first.attempt != 1 || first.event.ID != open[0].ID {
		t.Fatalf("first lease: %+v", first)
	}
	assertEmpty(service)
	// Simulate controller restart after a claim and verify recovery with the same delivery ID.
	exec("UPDATE notification_deliveries SET lease_until=now()-interval '1 second' WHERE id=$1", first.id)
	restarted := New(db, vault, "")
	restarted.transport.webhook.Transport = override
	second, err := restarted.claim(ctx)
	must(err)
	if second.id != first.id || second.lease == first.lease || second.attempt != 2 {
		t.Fatal("delivery lease was not recovered")
	}
	must(restarted.deliver(ctx, second))
	if got := id("SELECT status FROM notification_deliveries WHERE id=$1", first.id); got != "retrying" {
		t.Fatalf("HTTP 429 gave %s", got)
	}
	assertEmpty(restarted)
	exec("UPDATE notification_deliveries SET available_at=now() WHERE id=$1", first.id)
	third, err := restarted.claim(ctx)
	must(err)
	must(restarted.deliver(ctx, third))
	if len(messages) != 2 || <-messages != first.id || <-messages != first.id {
		t.Fatal("receiver did not observe a stable delivery idempotency key")
	}
	if items := list(org, false); len(items) != 1 || items[0].Delivered != 1 || items[0].Pending != 0 {
		t.Fatalf("delivery counters: %+v", items)
	}
	// Deliver the same open incident via SMTP while keeping its webhook idempotent.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	defer listener.Close()
	smtpAddress := listener.Addr().String()
	service.transport.privateRelay = smtpAddress
	service.transport.smtpTLS.RootCAs = x509.NewCertPool()
	service.transport.smtpTLS.RootCAs.AddCert(receiver.Certificate())
	mailReceived := make(chan error, 1)
	must(service.AddChannel(ctx, actor, ChannelInput{Name: "SMTP fixture", Kind: "smtp", Relay: smtpAddress,
		TLS: "starttls", From: "bbhyper@example.org", To: "operator@example.org", Username: "fixture", Password: "pass"}))
	exec("UPDATE host_connections SET status='unreachable' WHERE id=$1", host)
	smtpDelivery, err := service.claim(ctx)
	must(err)
	if smtpDelivery.kind != "smtp" || smtpDelivery.event.ID != first.event.ID {
		t.Fatal("SMTP delivery did not reference the same incident")
	}
	go func() {
		mailReceived <- receiveSMTP(listener, "starttls", receiver.TLS, smtpDelivery.id, "Test host")
	}()
	must(service.deliver(ctx, smtpDelivery))
	select {
	case err := <-mailReceived:
		must(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if items := list(org, false); len(items) != 1 || items[0].Delivered != 2 || items[0].Pending != 0 {
		t.Fatalf("same alarm did not reach both external channels: %+v", items)
	}
	must(service.DisableChannel(ctx, actor, smtpDelivery.channel))

	exec("UPDATE host_connections SET status='reachable' WHERE id=$1", host)
	exec("UPDATE host_connections SET status='unreachable' WHERE id=$1", host)
	next := list(org, false)
	if len(next) != 1 || next[0].ID == first.event.ID {
		t.Fatalf("second incident: %+v", next)
	}
	assertEmpty(restarted)
	if err := service.Acknowledge(ctx, other, next[0].ID); !errors.Is(err, ErrMissing) {
		t.Fatalf("foreign acknowledgment: %v", err)
	}
	must(service.Acknowledge(ctx, actor, next[0].ID))
	must(service.Acknowledge(ctx, actor, next[0].ID))
	inbox, err := service.Inbox(ctx, org)
	must(err)
	if inbox.Total != 0 || inbox.Critical != 0 || len(inbox.Alerts) != 0 || len(list(org, false)) != 1 {
		t.Fatalf("the acknowledged alert must leave the inbox and remain open: %+v", inbox)
	}
	assertEmpty(restarted)
	if got := id("SELECT status FROM notification_deliveries WHERE alert_id=$1", next[0].ID); got != "skipped" {
		t.Fatalf("acknowledged incident: %s", got)
	}
	if got := id("SELECT count(*)::text FROM audit_logs WHERE action='notifications.acknowledge' AND subject_id=$1", next[0].ID); got != "1" {
		t.Fatalf("acknowledgment audit count: %s", got)
	}
	exec("UPDATE host_connections SET status='reachable' WHERE id=$1", host)
	if len(list(org, true)) != 2 {
		t.Fatal("host recovery was not recorded")
	}

	job := id(`INSERT INTO jobs (id,organization_id,actor_id,host_id,kind,request)
		VALUES (gen_random_uuid(),$1,$2,$3,'vm.create','{}') RETURNING id::text`, org, actor.ID, host)
	exec("UPDATE jobs SET status='retrying' WHERE id=$1", job)
	if len(list(org, false)) != 0 {
		t.Fatal("nonterminal retry opened an alarm")
	}
	exec("UPDATE jobs SET status='failed' WHERE id=$1", job)
	exec("UPDATE jobs SET status='recovery_required',error_code='vm_result_unknown' WHERE id=$1", job)
	inbox, err = service.Inbox(ctx, org)
	must(err)
	if len(inbox.Alerts) != 1 || inbox.Alerts[0].JobErrorCode != "vm_result_unknown" {
		t.Fatalf("missing active job failure: %+v", inbox)
	}
	if items := list(org, false); len(items) != 1 || items[0].Kind != "job.failed" || items[0].SubjectID != job ||
		items[0].Severity != "critical" || items[0].Observations != 2 || items[0].Pending != 1 || items[0].JobErrorCode != "vm_result_unknown" {
		t.Fatalf("job threshold: %+v", items)
	}
	must(service.DisableChannel(ctx, actor, channel))
	assertEmpty(restarted)
	if got := id("SELECT octet_length(settings)::text FROM notification_channels WHERE id=$1", channel); got != "0" {
		t.Fatal("disabled channel retained active settings")
	}
	exec("UPDATE jobs SET status='queued' WHERE id=$1", job)
	if len(list(org, false)) != 0 || len(list(org, true)) != 3 {
		t.Fatal("job recovery was not recorded")
	}

	for _, alert := range list(org, true) {
		if alert.JobErrorCode != "" {
			t.Fatal("resolved incident used current job error")
		}
	}
	exec(`INSERT INTO alerts (organization_id,subject_id,kind,severity,source_name)
		SELECT $1,gen_random_uuid(),'job.failed',CASE WHEN n=1 THEN 'critical' ELSE 'warning' END,n::text
		FROM generate_series(1,51) n`, foreign)
	inbox, err = service.Inbox(ctx, foreign)
	must(err)
	if inbox.Total != 51 || inbox.Critical != 1 || len(inbox.Alerts) != 50 || inbox.Alerts[0].Severity != "critical" {
		t.Fatalf("the inbox count and critical priority must include entries beyond one page: %+v", inbox)
	}
	inbox, err = service.Inbox(ctx, org)
	must(err)
	if inbox.Total != 0 {
		t.Fatalf("another organization's alerts appeared in the inbox: %+v", inbox)
	}

	channel = id("INSERT INTO notification_channels (organization_id,kind,name,settings) VALUES ($1,'webhook','HA delivery fixture',$2) RETURNING id::text", org, []byte{1})
	exec("SELECT record_alert($1,$2,gen_random_uuid(),'ha.failover.guest-timeout','warning','Recovered guest')", org, host)
	current := list(org, false)
	if len(current) != 1 || current[0].Kind != "ha.failover.guest-timeout" {
		t.Fatalf("completed HA event was not visible: %+v", current)
	}
	must(service.Acknowledge(ctx, actor, current[0].ID))
	ha, err := restarted.claim(ctx)
	must(err)
	if ha.event.ID != current[0].ID || ha.channel != channel {
		t.Fatalf("acknowledgment withdrew a completed HA delivery: %+v", ha)
	}
	assertEmpty(restarted)
	t.Run("installer launch observations", func(t *testing.T) {
		system := id("SELECT gen_random_uuid()::text")
		launch := func(orgID, userID, status string) string {
			return id(`INSERT INTO bmc_installer_launches
 (id,organization_id,actor_id,origin,system_path,system_uuid,slot_path,certificate_hash,manifest_id,version,status,reason)
 VALUES(gen_random_uuid(),$1,$2,'https://fixture.invalid','/fixture',$3,'/slot','hash','manifest','1',$4,'fixture details') RETURNING id::text`, orgID, userID, system, status)
		}
		active := func(orgID string) string {
			return id(`SELECT COALESCE(string_agg(kind||':'||observations::text||':'||source_name,','),'') FROM alerts
 WHERE organization_id=$1 AND subject_id=$2 AND resolved_at IS NULL`, orgID, system)
		}
		launch(org, actor.ID, "failed")
		launch(org, actor.ID, "failed")
		launch(foreign, other.ID, "failed")
		if active(org) != "node.install-failed:2:BMC "+system {
			t.Fatal("failed install not deduplicated or unexpected source label")
		}
		pending := launch(org, actor.ID, "needs_check")
		exec("UPDATE bmc_installer_launches SET status='needs_check' WHERE id=$1", pending)
		if active(org) != "node.install-unconfirmed:1:BMC "+system {
			t.Fatal("uncertain startup reported as a confirmed failure")
		}
		exec("UPDATE bmc_installer_launches SET status='closed' WHERE id=$1", pending)
		if active(org) != "" || active(foreign) != "node.install-failed:1:BMC "+system {
			t.Fatal("resolution crossed organizations")
		}
		launch(foreign, other.ID, "started")
		if active(foreign) != "" {
			t.Fatal("successful relaunch did not resolve previous failure")
		}
	})
	t.Run("signed releases", func(t *testing.T) {
		foreign := id("INSERT INTO organizations (name) VALUES ('release alerts') RETURNING id::text")
		for range 2 {
			must(service.ObserveUpdate(ctx, foreign, "stable", "1.2.3"))
		}
		first := list(foreign, false)
		if len(first) != 1 || first[0].Kind != "update.available" || first[0].Observations != 2 || first[0].HostID != "" {
			t.Fatalf("unexpected update incidents: %+v", first)
		}
		must(service.ObserveUpdate(ctx, foreign, "beta", "1.3.0-beta.1"))
		must(service.ObserveUpdate(ctx, foreign, "stable", "1.2.4"))
		if rows := list(foreign, false); len(rows) != 2 {
			t.Fatalf("channel isolation: %+v", rows)
		}
		must(service.ObserveUpdate(ctx, foreign, "stable", ""))
		if rows := list(foreign, false); len(rows) != 1 || rows[0].Source != "beta · 1.3.0-beta.1" {
			t.Fatalf("channel resolution: %+v", rows)
		}
		must(service.ObserveUpdate(ctx, foreign, "beta", ""))
	})
}

func TestSMTPRequiresTLS(t *testing.T) {
	certServer := httptest.NewTLSServer(http.NotFoundHandler())
	certServer.Close()
	roots := x509.NewCertPool()
	roots.AddCert(certServer.Certificate())
	config := &tls.Config{Certificates: certServer.TLS.Certificates, MinVersion: tls.VersionTLS12}
	for _, mode := range []string{"implicit", "starttls", "plaintext"} {
		t.Run(mode, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			output := make(chan error, 1)
			go func() { output <- receiveSMTP(listener, mode, config, "stable-delivery", "Første vært") }()
			sender := newTransport(listener.Addr().String())
			sender.smtpTLS.RootCAs = roots
			input := ChannelInput{Kind: "smtp", Relay: listener.Addr().String(), TLS: mode, Username: "fixture", Password: "pass",
				From: "bbhyper@example.org", To: "operator@example.org"}
			if mode == "plaintext" {
				input.TLS = "starttls"
			}
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			result := sender.send(ctx, input, "stable-delivery", event{ID: "test-alert", Kind: "host.unreachable", Severity: "critical",
				Source: "Første vært", FirstSeen: time.Now()})
			if result.delivered != (mode != "plaintext") {
				t.Fatalf("SMTP delivery outcome: %+v", result)
			}
			select {
			case err := <-output:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

func TestWebhookProfilesAndBoundary(t *testing.T) {
	seen := make(chan map[string]any, 4)
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/disallowed", http.StatusTemporaryRedirect)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		seen <- payload
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()
	sender := newTransport("")
	override := receiver.Client().Transport.(*http.Transport).Clone()
	override.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, receiver.Listener.Addr().String())
	}
	override.TLSClientConfig.ServerName = "127.0.0.1"
	sender.webhook.Transport = override
	a := event{ID: "test-alert", Kind: "host.unreachable", Source: "<!everyone>"}
	for _, profile := range []struct{ kind, expected string }{
		{"slack", "text"}, {"discord", "allowed_mentions"}, {"teams", "attachments"},
	} {
		input := ChannelInput{Kind: profile.kind, URL: "https://fixture.example.org/profile"}
		if result := sender.send(t.Context(), input, "delivery", a); !result.delivered {
			t.Fatalf("%s delivery failed: %+v", profile.kind, result)
		}
		if payload := <-seen; payload[profile.expected] == nil {
			t.Fatalf("%s payload missing %q", profile.kind, profile.expected)
		}
	}
	if result := sender.send(t.Context(), ChannelInput{Kind: "webhook", URL: "https://fixture.example.org/redirect"}, "delivery", a); result.delivered || len(seen) != 0 {
		t.Fatal("notification followed a redirect")
	}
	for _, target := range []string{"http://example.org", "https://127.0.0.1/", "https://[::ffff:10.1.2.3]/", "https://user:pass@example.org/"} {
		if sender.validChannel(ChannelInput{Kind: "webhook", URL: target}) {
			t.Fatalf("unexpected webhook destination %s", target)
		}
	}
}

func receiveSMTP(listener net.Listener, mode string, config *tls.Config, deliveryID, source string) error {
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		return err
	}
	if mode == "implicit" {
		conn = tls.Server(conn, config)
	}
	proto := textproto.NewConn(conn)
	if err := proto.PrintfLine("220 fixture ESMTP"); err != nil {
		return err
	}
	if mode == "starttls" {
		if err := smtpExchange(proto, "EHLO", "250-fixture\r\n250 STARTTLS"); err != nil {
			return err
		}
		if err := smtpExchange(proto, "STARTTLS", "220 ready"); err != nil {
			return err
		}
		proto = textproto.NewConn(tls.Server(conn, config))
	}
	if mode == "plaintext" {
		if err := smtpExchange(proto, "EHLO", "250 fixture"); err != nil {
			return err
		}
		if command, err := proto.ReadLine(); err == nil && strings.HasPrefix(command, "AUTH") {
			return errors.New("SMTP credentials leaked before TLS")
		}
		return nil
	}
	authLine := "AUTH PLAIN " + base64.StdEncoding.EncodeToString([]byte("\x00fixture\x00pass"))
	for _, exchange := range [][2]string{{"EHLO", "250-fixture\r\n250 AUTH PLAIN"}, {authLine, "235 accepted"},
		{"MAIL FROM:<bbhyper@example.org>", "250 ok"}, {"RCPT TO:<operator@example.org>", "250 ok"}, {"DATA", "354 body"}} {
		if err := smtpExchange(proto, exchange[0], exchange[1]); err != nil {
			return err
		}
	}
	body, err := proto.ReadDotBytes()
	if err != nil {
		return err
	}
	headers, payload, ok := strings.Cut(string(body), "\n\n")
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if !ok || err != nil || !strings.Contains(headers, "Message-ID: <"+deliveryID+"@example.org>") ||
		!strings.Contains(string(decoded), source) {
		return errors.New("SMTP server did not receive expected message")
	}
	return proto.PrintfLine("250 accepted")
}

func smtpExchange(conn *textproto.Conn, prefix, reply string) error {
	command, err := conn.ReadLine()
	if err != nil {
		return err
	}
	if !strings.HasPrefix(command, prefix) {
		return fmt.Errorf("unexpected SMTP command before %s", strings.Fields(prefix)[0])
	}
	return conn.PrintfLine("%s", reply)
}

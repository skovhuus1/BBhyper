package notifications

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"net/smtp"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"virtualization-platform/backend/media"
)

type deliveryTransport struct {
	webhook      *http.Client
	privateRelay string
	smtpTLS      *tls.Config
}

func newTransport(privateRelay string) deliveryTransport {
	return deliveryTransport{
		webhook: &http.Client{Timeout: 15 * time.Second, CheckRedirect: noRedirect, Transport: &http.Transport{
			DialContext: media.DialPublic, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10,
		}},
		privateRelay: privateRelay, smtpTLS: &tls.Config{MinVersion: tls.VersionTLS12},
	}
}

func (t deliveryTransport) validChannel(c ChannelInput) bool {
	switch c.Kind {
	case "webhook", "slack", "teams", "discord":
		u, err := url.Parse(c.URL)
		if err != nil || len(c.URL) > 4096 || u.Scheme != "https" || u.User != nil || u.Hostname() == "" ||
			u.Fragment != "" || u.Opaque != "" || strings.Contains(u.Hostname(), "%") ||
			(c.Kind != "webhook" && c.SigningKey != "") || len(c.SigningKey) > 256 ||
			c.Relay != "" || c.TLS != "" || c.Username != "" || c.Password != "" || c.From != "" || c.To != "" {
			return false
		}
		ip, err := netip.ParseAddr(u.Hostname())
		return err != nil || media.PublicIP(ip)
	case "smtp":
		if !ValidRelay(c.Relay) || (c.TLS != "starttls" && c.TLS != "implicit") ||
			c.URL != "" || c.SigningKey != "" || (c.Username == "") != (c.Password == "") ||
			len(c.Username) > 255 || len(c.Password) > 1024 || strings.ContainsAny(c.Username+c.Password, "\x00\r\n") ||
			!mailbox(c.From) || !mailbox(c.To) {
			return false
		}
		host, _, _ := net.SplitHostPort(c.Relay)
		ip, err := netip.ParseAddr(host)
		return c.Relay == t.privateRelay || err != nil || media.PublicIP(ip)
	default:
		return false
	}
}

func ValidRelay(target string) bool {
	host, port, err := net.SplitHostPort(target)
	number, portErr := strconv.Atoi(port)
	return err == nil && portErr == nil && host != "" && len(host) <= 253 && number > 0 && number <= 65535 &&
		!strings.ContainsAny(host, " \t\r\n/%[]")
}

func mailbox(value string) bool {
	if len(value) > 254 || strings.IndexFunc(value, func(r rune) bool { return r < 33 || r > 126 }) >= 0 ||
		strings.ContainsAny(value, "<>\"\\") || strings.Count(value, "@") != 1 {
		return false
	}
	a, err := mail.ParseAddress(value)
	return err == nil && a.Address == value && a.Name == ""
}

type event struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Severity  string    `json:"severity"`
	Source    string    `json:"source"`
	HostID    string    `json:"hostId"`
	SubjectID string    `json:"subjectId"`
	FirstSeen time.Time `json:"firstSeen"`
}

func (e event) text() string {
	source := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, e.Source)
	runes := []rune(source)
	if len(runes) > 200 {
		source = string(runes[:200])
	}
	return fmt.Sprintf("BBHyper [%s] %s — %s (%s)", e.Severity, e.Kind, source, e.ID)
}

// outcome stores only delivery state. Transport errors may contain secrets in URLs or server responses.
type outcome struct {
	delivered bool
	retry     bool
	delay     time.Duration
}

func (t deliveryTransport) send(ctx context.Context, c ChannelInput, id string, e event) outcome {
	if !t.validChannel(c) {
		return outcome{}
	}
	if c.Kind == "smtp" {
		err := t.sendMail(ctx, c, id, e)
		var reply *textproto.Error
		return outcome{delivered: err == nil, retry: err != nil && (!errors.As(err, &reply) || reply.Code < 500)}
	}
	payload, err := json.Marshal(webhookPayload(c.Kind, e))
	if err != nil {
		return outcome{}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(payload))
	if err != nil {
		return outcome{}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", id)
	if c.SigningKey != "" {
		mac := hmac.New(sha256.New, []byte(c.SigningKey))
		_, _ = mac.Write(payload)
		req.Header.Set("X-BBHyper-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := t.webhook.Do(req)
	if err != nil {
		return outcome{retry: true}
	}
	defer resp.Body.Close()
	delivered := resp.StatusCode >= 200 && resp.StatusCode < 300
	retry := resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout
	return outcome{delivered: delivered, retry: retry, delay: retryDelay(resp.Header.Get("Retry-After"))}
}

func retryDelay(value string) time.Duration {
	var d time.Duration
	if seconds, err := strconv.ParseInt(value, 10, 32); err == nil {
		d = time.Duration(seconds) * time.Second
	} else if until, err := http.ParseTime(value); err == nil {
		d = time.Until(until)
	}
	return max(0, min(15*time.Minute, d))
}

func webhookPayload(kind string, e event) any {
	switch kind {
	case "slack":
		return map[string]any{"text": strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(e.text()), "mrkdwn": false}
	case "discord":
		return map[string]any{"content": e.text(), "allowed_mentions": map[string]any{"parse": []string{}}}
	case "teams":
		return map[string]any{"type": "message", "attachments": []any{map[string]any{
			"contentType": "application/vnd.microsoft.card.adaptive", "contentUrl": nil,
			"content": map[string]any{
				"$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "type": "AdaptiveCard", "version": "1.2",
				"body": []any{map[string]any{"type": "TextBlock", "text": e.text(), "wrap": true}},
			},
		}}}
	default:
		return e
	}
}

func (t deliveryTransport) sendMail(ctx context.Context, c ChannelInput, id string, e event) error {
	dial := media.DialPublic
	if c.Relay == t.privateRelay {
		dial = (&net.Dialer{Timeout: 5 * time.Second}).DialContext
	}
	conn, err := dial(ctx, "tcp", c.Relay)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return err
		}
	}
	host, _, _ := net.SplitHostPort(c.Relay)
	config := t.smtpTLS.Clone()
	config.ServerName = host
	var secured net.Conn = conn
	if c.TLS == "implicit" {
		secured = tls.Client(conn, config)
	}
	client, err := smtp.NewClient(secured, host)
	if err != nil {
		return err
	}
	defer client.Close()
	if c.TLS == "starttls" {
		if err := client.StartTLS(config); err != nil {
			return err
		}
	}
	if c.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", c.Username, c.Password, host)); err != nil {
			return err
		}
	}
	if err := client.Mail(c.From); err != nil {
		return err
	}
	if err := client.Rcpt(c.To); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := io.WriteString(writer, mailMessage(c, id, e)); err != nil {
		return err
	}
	return writer.Close()
}

func mailMessage(c ChannelInput, id string, e event) string {
	_, domain, _ := strings.Cut(c.From, "@")
	body := base64.StdEncoding.EncodeToString([]byte(e.text() + "\r\n"))
	var message strings.Builder
	fmt.Fprintf(&message, "From: <%s>\r\nTo: <%s>\r\nSubject: BBHyper alert\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\n", c.From, c.To, e.FirstSeen.UTC().Format(time.RFC1123Z), id, domain)
	message.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
	for len(body) > 76 {
		message.WriteString(body[:76] + "\r\n")
		body = body[76:]
	}
	message.WriteString(body + "\r\n")
	return message.String()
}

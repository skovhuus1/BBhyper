package nodepreflight

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

var (
	ErrTarget       = errors.New("invalid or disallowed node target")
	ErrFingerprint  = errors.New("the node SSH fingerprint does not match")
	ErrConnect      = errors.New("the node SSH connection could not be established")
	ErrCredentials  = errors.New("the SSH credential is invalid")
	ErrAuthenticate = errors.New("the node SSH login could not be established")
	ErrRoot         = errors.New("the SSH session does not have root privileges")
	ErrInspection   = errors.New("the node inspection did not return valid results")
	ErrBusy         = errors.New("the node installer is already inspecting a host")
)

type Target struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
}

type HostKey struct {
	Target
	IP          string `json:"ip"`
	Fingerprint string `json:"fingerprint"`
	Algorithm   string `json:"algorithm"`
}

type Request struct {
	Target
	IP          string `json:"ip"`
	Fingerprint string `json:"fingerprint"`
	User        string `json:"user,omitempty"`
	Password    []byte `json:"-"`
	PrivateKey  []byte `json:"-"`
	Passphrase  []byte `json:"-"`
}

func (request Request) Clear() {
	clear(request.Password)
	clear(request.PrivateKey)
	clear(request.Passphrase)
}

var hostLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var userName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,63}$`)

func (target Target) normalize() (Target, error) {
	target.Address = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(target.Address), "."))
	if target.Port == 0 {
		target.Port = 22
	}
	if target.Port < 1 || target.Port > 65535 || target.Address == "" || len(target.Address) > 253 {
		return Target{}, ErrTarget
	}
	if addr, err := netip.ParseAddr(target.Address); err == nil {
		if !permittedIP(addr) {
			return Target{}, ErrTarget
		}
		target.Address = addr.Unmap().String()
		return target, nil
	}
	for _, part := range strings.Split(target.Address, ".") {
		if !hostLabel.MatchString(part) {
			return Target{}, ErrTarget
		}
	}
	return target, nil
}

func permittedIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.Zone() == "" && addr.IsGlobalUnicast() && !addr.IsLoopback() && !addr.IsLinkLocalUnicast()
}

type Service struct {
	lookup func(context.Context, string, string) ([]netip.Addr, error)
	dial   func(context.Context, string, string) (net.Conn, error)
	slots  chan struct{}
}

func New() *Service {
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	return &Service{lookup: net.DefaultResolver.LookupNetIP, dial: dialer.DialContext, slots: make(chan struct{}, 2)}
}

func (s *Service) targetIP(ctx context.Context, address, selected string) (netip.Addr, error) {
	var expected netip.Addr
	if selected != "" {
		var err error
		expected, err = netip.ParseAddr(selected)
		if err != nil || !permittedIP(expected) {
			return netip.Addr{}, ErrTarget
		}
		expected = expected.Unmap()
	}
	if addressIP, err := netip.ParseAddr(address); err == nil {
		if expected.IsValid() && addressIP.Unmap() != expected {
			return netip.Addr{}, ErrTarget
		}
		return addressIP.Unmap(), nil
	}
	lookup, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	addresses, err := s.lookup(lookup, "ip", address)
	if err != nil {
		return netip.Addr{}, ErrConnect
	}
	for _, addr := range addresses {
		if permittedIP(addr) && (!expected.IsValid() || addr.Unmap() == expected) {
			return addr.Unmap(), nil
		}
	}
	return netip.Addr{}, ErrTarget
}

func (s *Service) Probe(ctx context.Context, target Target) (HostKey, error) {
	target, err := target.normalize()
	if err != nil {
		return HostKey{}, err
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		return HostKey{}, ErrBusy
	}
	ctx, stop := context.WithTimeout(ctx, 9*time.Second)
	defer stop()
	ip, err := s.targetIP(ctx, target.Address, "")
	if err != nil {
		return HostKey{}, err
	}
	var result HostKey
	probed := errors.New("SSH host key captured before user authentication")
	config := &ssh.ClientConfig{User: "root", HostKeyCallback: func(_ string, _ net.Addr, public ssh.PublicKey) error {
		result = HostKey{Target: target, IP: ip.String(), Fingerprint: ssh.FingerprintSHA256(public), Algorithm: public.Type()}
		return probed
	}}
	socket, release, err := s.connect(ctx, ip, target.Port)
	if err != nil {
		return HostKey{}, err
	}
	defer release()
	_, _, _, err = ssh.NewClientConn(socket, net.JoinHostPort(ip.String(), strconv.Itoa(target.Port)), config)
	if !errors.Is(err, probed) || result.Fingerprint == "" {
		return HostKey{}, ErrConnect
	}
	return result, nil
}

func (s *Service) Inspect(ctx context.Context, request Request) (Report, error) {
	ctx, stop := context.WithTimeout(ctx, 22*time.Second)
	defer stop()
	return s.inspect(ctx, request, nil)
}

func (s *Service) inspect(ctx context.Context, request Request, after func(Report, *ssh.Client) error) (Report, error) {
	defer request.Clear()
	target, err := request.Target.normalize()
	if err != nil || request.IP == "" {
		return Report{}, ErrTarget
	}
	if !validFingerprint(request.Fingerprint) {
		return Report{}, ErrFingerprint
	}
	user := request.User
	if user == "" {
		user = "root"
	}
	if !userName.MatchString(user) {
		return Report{}, ErrCredentials
	}
	method, err := credential(request)
	if err != nil {
		return Report{}, err
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		return Report{}, ErrBusy
	}
	ip, err := s.targetIP(ctx, target.Address, request.IP)
	if err != nil {
		return Report{}, err
	}
	socket, release, err := s.connect(ctx, ip, target.Port)
	if err != nil {
		return Report{}, err
	}
	defer release()
	deadline, _ := ctx.Deadline()
	if err := socket.SetDeadline(minDeadline(deadline, time.Now().Add(22*time.Second))); err != nil {
		return Report{}, ErrConnect
	}
	verified := HostKey{Target: target, IP: ip.String()}
	config := &ssh.ClientConfig{User: user, Auth: []ssh.AuthMethod{method},
		HostKeyCallback: func(_ string, _ net.Addr, public ssh.PublicKey) error {
			fingerprint := ssh.FingerprintSHA256(public)
			if subtle.ConstantTimeCompare([]byte(fingerprint), []byte(request.Fingerprint)) != 1 {
				return ErrFingerprint
			}
			verified.Fingerprint, verified.Algorithm = fingerprint, public.Type()
			return nil
		}}
	conn, channels, messages, err := ssh.NewClientConn(socket, net.JoinHostPort(ip.String(), strconv.Itoa(target.Port)), config)
	if errors.Is(err, ErrFingerprint) {
		return Report{}, ErrFingerprint
	}
	if err != nil {
		if verified.Fingerprint == "" {
			return Report{}, ErrConnect
		}
		return Report{}, ErrAuthenticate
	}
	client := ssh.NewClient(conn, channels, messages)
	defer client.Close()
	output, err := runInventory(client)
	if err != nil {
		return Report{}, err
	}
	report, err := parseInventory(verified, output)
	if err != nil || after == nil {
		return report, err
	}
	if err := socket.SetDeadline(deadline); err != nil {
		return Report{}, ErrConnect
	}
	return report, after(report, client)
}

func minDeadline(left, right time.Time) time.Time {
	if !left.IsZero() && left.Before(right) {
		return left
	}
	return right
}

func validFingerprint(fingerprint string) bool {
	hash, ok := strings.CutPrefix(fingerprint, "SHA256:")
	if !ok || len(hash) != 43 {
		return false
	}
	raw, err := base64.RawStdEncoding.Strict().DecodeString(hash)
	return err == nil && len(raw) == 32
}

func credential(request Request) (ssh.AuthMethod, error) {
	if len(request.Password) > 1024 || len(request.PrivateKey) > 16384 || len(request.Passphrase) > 1024 ||
		(len(request.Password) > 0) == (len(request.PrivateKey) > 0) {
		return nil, ErrCredentials
	}
	if len(request.Password) > 0 {
		if len(request.Passphrase) != 0 {
			return nil, ErrCredentials
		}
		return ssh.PasswordCallback(func() (string, error) { return string(request.Password), nil }), nil
	}
	var signer ssh.Signer
	var err error
	if len(request.Passphrase) == 0 {
		signer, err = ssh.ParsePrivateKey(request.PrivateKey)
	} else {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(request.PrivateKey, request.Passphrase)
	}
	if err != nil {
		return nil, ErrCredentials
	}
	return ssh.PublicKeys(signer), nil
}

func (s *Service) connect(ctx context.Context, ip netip.Addr, port int) (net.Conn, func(), error) {
	socket, err := s.dial(ctx, "tcp", net.JoinHostPort(ip.String(), strconv.Itoa(port)))
	if err != nil {
		return nil, nil, ErrConnect
	}
	if deadline, ok := ctx.Deadline(); ok {
		if err := socket.SetDeadline(deadline); err != nil {
			socket.Close()
			return nil, nil, ErrConnect
		}
	}
	stop := context.AfterFunc(ctx, func() { _ = socket.Close() })
	return socket, func() { stop(); _ = socket.Close() }, nil
}

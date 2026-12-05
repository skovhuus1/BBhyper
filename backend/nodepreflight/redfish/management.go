package redfish

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"time"
)

var ErrManagementTarget = errors.New("invalid or disallowed Redfish management target")

// NewManagement pins the allowed address for a browser-initiated inspection.
// The HTTPS origin remains the TLS identity even when DNS is used to find it.
func NewManagement(ctx context.Context, origin, user, password string, trustPEM []byte) (*Client, error) {
	client, err := New(origin, user, password, trustPEM)
	if err != nil {
		return nil, err
	}
	resolve, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ip, err := managementAddress(resolve, client.origin.Hostname(), net.DefaultResolver.LookupNetIP)
	if err != nil {
		return nil, err
	}
	port := client.origin.Port()
	if port == "" {
		port = "443"
	}
	socket := net.JoinHostPort(ip.String(), port)
	dialer := net.Dialer{Timeout: 4 * time.Second}
	client.http.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, socket)
	}
	return client, nil
}

func managementAddress(ctx context.Context, name string,
	lookup func(context.Context, string, string) ([]netip.Addr, error)) (netip.Addr, error) {
	if ip, err := netip.ParseAddr(name); err == nil {
		if managementIP(ip) {
			return ip.Unmap(), nil
		}
		return netip.Addr{}, ErrManagementTarget
	}
	addresses, err := lookup(ctx, "ip", name)
	if err != nil {
		return netip.Addr{}, ErrManagementTarget
	}
	for _, ip := range addresses {
		if managementIP(ip) {
			return ip.Unmap(), nil
		}
	}
	return netip.Addr{}, ErrManagementTarget
}

func managementIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.Zone() == "" && ip.IsGlobalUnicast() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()
}

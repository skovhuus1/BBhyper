package redfish

import (
	"context"
	"errors"
	"net/netip"
	"testing"
)

func TestManagementAddressPinsPermittedDNSAddress(t *testing.T) {
	tests := []struct {
		name string
		dns  []string
		want string
		err  bool
	}{
		{name: "10.0.0.42", want: "10.0.0.42"},
		{name: "fd12::aa", want: "fd12::aa"},
		{name: "127.0.0.1", err: true},
		{name: "::ffff:127.0.0.1", err: true},
		{name: "169.254.169.254", err: true},
		{name: "fe80::42", err: true},
		{name: "bmc.example.net", dns: []string{"127.0.0.1", "10.0.0.42", "10.0.0.43"}, want: "10.0.0.42"},
		{name: "bad.example.net", dns: []string{"127.0.0.1", "169.254.169.254"}, err: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookups := 0
			got, err := managementAddress(t.Context(), tt.name, func(_ context.Context, network, name string) ([]netip.Addr, error) {
				lookups++
				if network != "ip" || name != tt.name {
					t.Fatalf("unexpected DNS query %s %s", network, name)
				}
				var ips []netip.Addr
				for _, value := range tt.dns {
					ips = append(ips, netip.MustParseAddr(value))
				}
				return ips, nil
			})
			if tt.err && !errors.Is(err, ErrManagementTarget) || !tt.err && (err != nil || got.String() != tt.want) {
				t.Fatalf("address = %s, error = %v", got, err)
			}
			if tt.dns == nil && lookups != 0 || tt.dns != nil && lookups != 1 {
				t.Fatalf("unexpected DNS lookup count %d", lookups)
			}
		})
	}
}

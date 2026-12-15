package compute

import (
	"bytes"
	"strings"
	"testing"

	"virtualization-platform/network-engine"
)

func TestUbuntuStaticProfile(t *testing.T) {
	id := NewID()
	n := UbuntuNetwork{"192.0.2.5/24", "192.0.2.1", []string{"192.0.2.53", "192.0.2.54"}}
	profile := UbuntuProfile{Hostname: "testbox", Username: "sample", PasswordHash: "$6$testsalt$" + strings.Repeat("A", 86), Network: &n}
	dir := t.TempDir()
	if err := SaveUbuntuProfile(dir, id, profile); err != nil {
		t.Fatal(err)
	}
	c, err := loadUbuntuCredential(ubuntuCredentialPath(dir, id))
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveUbuntuProfile(dir, id, c.Profile); err != nil {
		t.Fatal(err)
	}
	vm := Definition{ID: id, NetworkVLAN: 2}
	body, err := ubuntuCloudConfig(c, vm)
	if err != nil {
		t.Fatal(err)
	}
	again, err := ubuntuCloudConfig(c, vm)
	if err != nil || !bytes.Equal(body, again) {
		t.Fatal("non-repeatable seed")
	}
	for _, want := range []string{network.MAC(id), n.Address, n.Gateway, n.DNS[0], n.DNS[1], "resolvectl dns", "ip -4 route", "network-online.target"} {
		if !bytes.Contains(body, []byte(want)) {
			t.Errorf("missing %s", want)
		}
	}
	vm.NetworkVLAN = 0
	if _, err := ubuntuCloudConfig(c, vm); err == nil {
		t.Fatal("network profile without NIC")
	}
	n.DNS[0] = "192.0.2.55"
	if err := SaveUbuntuProfile(dir, id, profile); err == nil {
		t.Fatal("changed DNS accepted on retry")
	}
	for _, bad := range []UbuntuNetwork{
		{"192.0.2.0/24", "", n.DNS}, {"192.0.2.255/24", "", n.DNS}, {"::1/128", "", n.DNS},
		{n.Address, "192.0.2.5", n.DNS}, {n.Address, "192.0.3.1", n.DNS}, {n.Address, "", nil},
		{n.Address, "", []string{"1.1.1.1", "1.1.1.1"}}, {n.Address, "", []string{"1.1.1.1'"}},
	} {
		if bad.valid() {
			t.Errorf("invalid network accepted %v", bad)
		}
	}
}

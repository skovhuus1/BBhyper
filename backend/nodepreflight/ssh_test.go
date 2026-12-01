package nodepreflight

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestInspectionPinsHostKeyBeforeAuthentication(t *testing.T) {
	var logins atomic.Int32
	service, officialKey := inspectionFixture(t, &logins)
	target := Target{Address: "192.0.2.10"}
	key, err := service.Probe(t.Context(), target)
	if err != nil || key.Fingerprint != officialKey || key.Port != 22 || logins.Load() != 0 {
		t.Fatalf("probe did not return the pinned host key without authenticating: %+v %v", key, err)
	}

	password := []byte("fixture-password")
	request := Request{Target: target, IP: key.IP, Fingerprint: "SHA256:" + strings.Repeat("A", 43), Password: password}
	if _, err := service.Inspect(t.Context(), request); !errors.Is(err, ErrFingerprint) || logins.Load() != 0 {
		t.Fatalf("the unexpected host key reached authentication: %v", err)
	}
	if strings.Trim(string(password), "\x00") != "" {
		t.Fatal("the request's password buffer was not cleared")
	}

	request.Fingerprint = key.Fingerprint
	request.User = "operator"
	request.Password = []byte("fixture-password")
	if _, err := service.Inspect(t.Context(), request); !errors.Is(err, ErrRoot) {
		t.Fatalf("non-root inspection returned %v", err)
	}

	request.User = "root"
	request.Password = []byte("fixture-password")
	report, err := service.Inspect(t.Context(), request)
	if err != nil || logins.Load() != 2 || report.HostKey != key || report.Status != "review_required" ||
		report.CPU.Logical != 8 || report.Proposal.Management != "enp4s0" || report.VMs != 1 || report.Containers != 1 {
		t.Fatalf("unexpected inspection: %+v, %v", report, err)
	}
	if !slices.Equal(report.Findings, []string{"existing_guests", "active_workloads", "existing_data_mounts"}) ||
		!slices.Equal(report.Proposal.Roles, []string{"storage", "compute"}) || !slices.Equal(report.Proposal.StorageCandidates, []string{"vdb"}) ||
		len(report.Disks) != 3 || report.Disks[1].Type != "raid1" {
		t.Fatalf("unexpected findings, RAID inventory or roles: %+v", report)
	}
}

func TestInspectRejectsLocalAndUnpinnedTargets(t *testing.T) {
	service := New()
	service.dial = func(context.Context, string, string) (net.Conn, error) {
		t.Error("an invalid target reached the dialer")
		return nil, ErrConnect
	}
	for _, value := range []string{"127.0.0.1", "::ffff:127.0.0.1", "169.254.169.254", "fe80::1", "https://example.test/"} {
		if _, err := service.Probe(t.Context(), Target{Address: value}); !errors.Is(err, ErrTarget) {
			t.Errorf("unexpected result for %q: %v", value, err)
		}
	}
	request := Request{Target: Target{Address: "192.0.2.10"}, IP: "192.0.2.11",
		Fingerprint: "SHA256:" + strings.Repeat("A", 43), Password: []byte("fixture-password")}
	if _, err := service.Inspect(t.Context(), request); !errors.Is(err, ErrTarget) {
		t.Errorf("an unpinned address was accepted: %v", err)
	}
}

func inspectionFixture(t *testing.T, logins *atomic.Int32) (*Service, string) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		logins.Add(1)
		if string(password) != "fixture-password" {
			return nil, ErrAuthenticate
		}
		return nil, nil
	}}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			socket, err := listener.Accept()
			if err != nil {
				return
			}
			go serveInspection(socket, config)
		}
	}()
	service := New()
	var dialer net.Dialer
	service.dial = func(ctx context.Context, network, destination string) (net.Conn, error) {
		if destination != "192.0.2.10:22" {
			return nil, ErrTarget
		}
		return dialer.DialContext(ctx, network, listener.Addr().String())
	}
	return service, ssh.FingerprintSHA256(signer.PublicKey())
}

func serveInspection(socket net.Conn, config *ssh.ServerConfig) {
	defer socket.Close()
	conn, channels, messages, err := ssh.NewServerConn(socket, config)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(messages)
	for incoming := range channels {
		if incoming.ChannelType() != "session" {
			_ = incoming.Reject(ssh.UnknownChannelType, "unsupported channel")
			continue
		}
		channel, requests, err := incoming.Accept()
		if err != nil {
			return
		}
		defer channel.Close()
		for request := range requests {
			var exec struct{ Command string }
			if request.Type != "exec" || ssh.Unmarshal(request.Payload, &exec) != nil || exec.Command != "/bin/sh -s" {
				_ = request.Reply(false, nil)
				continue
			}
			_ = request.Reply(true, nil)
			body, err := io.ReadAll(channel)
			if err != nil || string(body) != inventoryScript {
				return
			}
			_, _ = io.WriteString(channel, testInventory(conn.User() == "root"))
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			return
		}
	}
}

func testInventory(root bool) string {
	fields := map[string]string{
		"uid": "0", "hostname": "node01", "kernel": "Linux 6.12.0 x86_64",
		"os":    "ID=debian\nVERSION_ID=13\nPRETTY_NAME=\"Debian 13\"",
		"flags": "systemd kvm_device", "memory": "16384000",
		"cpu":        `{"lscpu":[{"field":"CPU(s):","data":"8"},{"field":"Virtualization:","data":"AMD-V"}]}`,
		"disks":      `{"blockdevices":[{"name":"vda","type":"disk","size":409600,"mountpoints":[null],"children":[{"name":"vda1","type":"part","size":409600,"mountpoints":["/"]}]},{"name":"md0","type":"raid1","size":819200,"fstype":"ext4","mountpoints":["/data"]},{"name":"vdb","type":"disk","size":409600,"mountpoints":[null]}]}`,
		"interfaces": `[{"ifname":"enp4s0","operstate":"UP","addr_info":[{"local":"192.0.2.10","prefixlen":24}]}]`,
		"routes4":    `[{"dev":"enp5s0","metric":10}]`, "routes6": `[]`,
		"ssh_connection": "192.0.2.20 30290 192.0.2.10 22",
		"space":          "Filesystem 1-blocks Used Available Capacity Mounted on\n/dev/vda1 9000 1000 8000 1% /\n/dev/vda1 9000 1000 8000 1% /",
		"services":       "nginx.service loaded active running", "processes": "qemu-system-x86", "guests": "vm\ncontainer",
	}
	if !root {
		fields = map[string]string{"uid": "1000"}
	}
	var out strings.Builder
	for name, value := range fields {
		fmt.Fprintf(&out, "%s:%s\n", name, base64.StdEncoding.EncodeToString([]byte(value)))
	}
	return out.String()
}

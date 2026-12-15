package agent

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"golang.org/x/crypto/ssh"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"virtualization-platform/network-engine"

	"virtualization-platform/compute-engine"
)

func TestNativeUbuntuAgent(t *testing.T) {
	image := os.Getenv("BBHYPER_TEST_UBUNTU_AGENT_ISO")
	digest := os.Getenv("BBHYPER_TEST_UBUNTU_SHA256")
	if image == "" {
		t.Skip("run on a disposable Linux KVM runner with the BBHyper systemd unit installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	password := exec.CommandContext(ctx, "/usr/bin/openssl", "passwd", "-6", "-stdin")
	password.Stdin = strings.NewReader(compute.NewID() + "\n")
	hash, err := password.Output()
	if err != nil {
		t.Fatal(err)
	}
	id := compute.NewID()
	unit := "bbhyper-vm@" + id + ".service"
	diagnostics := make(chan string, 8)
	go watchUbuntuDiagnostics(ctx, "/run/bbhyper-guest-"+id+"/serial.sock", diagnostics)
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 20*time.Second)
		defer stop()
		if t.Failed() {
			log, _ := exec.CommandContext(cleanup, "/usr/bin/journalctl", "--no-pager", "-u", unit, "-n", "60").Output()
			t.Log(string(log))
			for line := range diagnostics {
				t.Log(line)
			}
		}
		_ = exec.CommandContext(cleanup, "/usr/bin/systemctl", "stop", unit).Run()
	})
	profile := &compute.UbuntuProfile{Hostname: "bbhyper-ubuntu", Username: "bbhyperqa",
		Timezone: "Europe/Copenhagen", PasswordHash: strings.TrimSpace(string(hash))}
	provider := Linux{AgentID: compute.NewID(), Version: "ci"}
	if os.Getenv("BBHYPER_TEST_UBUNTU_NETWORK") == "1" {
		op := compute.NewID()
		plan, err := provider.PlanPortGroup(ctx, op, PortGroupChange{PortGroup: network.PortGroup{VLAN: 203, Name: "Autoinstall"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = provider.ApplyPortGroup(ctx, op, plan); err != nil {
			t.Fatal(err)
		}
		public, _, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		key, err := ssh.NewPublicKey(public)
		if err != nil {
			t.Fatal(err)
		}
		profile.SSHKeys = []string{strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))}
		profile.Network = &compute.UbuntuNetwork{Address: "192.0.2.10/24", DNS: []string{"192.0.2.53"}}
	}
	inventory, err := provider.Inventory(ctx)
	if err != nil || !inventory.Capabilities.UbuntuAutoinstall {
		t.Fatalf("the agent cannot use Ubuntu Autoinstall: %v, %v", inventory.Capabilities, err)
	}
	request := VMRequest{Name: "CI Ubuntu Autoinstall", VCPUs: 2, MemoryMiB: 4096,
		DiskGiB: 16, ISO: filepath.Base(image), ISOSHA256: digest, Start: true, UbuntuProfile: profile}
	if profile.Network != nil {
		if !inventory.Capabilities.UbuntuStaticNetwork {
			t.Fatal("missing network capability")
		}
		request.NetworkVLAN = 203
	}
	result, err := provider.CreateVM(ctx, id, request)
	if err != nil || result != (VMResult{ID: id, State: "starting"}) {
		t.Fatalf("the agent did not queue systemd: %v, %v", result, err)
	}
	var phase string
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for phase != compute.UbuntuVerified {
		select {
		case <-ctx.Done():
			t.Fatalf("Ubuntu Autoinstall timed out at %s", phase)
		case <-tick.C:
			observed, err := provider.VerifyUbuntu(ctx, id, UbuntuVerification{})
			if err != nil || observed.ID != id {
				t.Fatalf("agent verification failed during %s: %v, %v", phase, observed, err)
			}
			if observed.Phase != phase {
				phase = observed.Phase
				t.Logf("Ubuntu agent phase: %s", phase)
			}
		}
	}
	finished, err := compute.Load(compute.DefinitionsDir, id)
	if err != nil || finished.ISO != "" || finished.FinishedInstallation != request.Definition(id).AttachedISO() {
		t.Fatalf("verified installation did not persist the original ISO release: %v, %v", finished, err)
	}
	if _, err := os.Stat(filepath.Join(compute.MediaDir, request.ISO)); err != nil {
		t.Fatalf("a library ISO was changed by verified installation: %v", err)
	}
	if _, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "restart", unit).CombinedOutput(); err != nil {
		t.Fatal(err)
	}
	if err := compute.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	replayed, err := provider.VerifyUbuntu(ctx, id, UbuntuVerification{})
	if err != nil || replayed.Phase != compute.UbuntuVerified || replayed.State != "running" {
		t.Fatalf("verified installation did not survive service restart: %v, %v", replayed, err)
	}
	t.Log("BBHYPER_UBUNTU_AGENT_OK systemd credentials, installed guest receipt and persisted ISO release")
}

func watchUbuntuDiagnostics(ctx context.Context, socket string, target chan<- string) {
	defer close(target)
	for ctx.Err() == nil {
		connection, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
		if err == nil {
			stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
			lines := bufio.NewScanner(connection)
			for lines.Scan() {
				line := lines.Text()
				if strings.Contains(line, "BBHyper guest verification") {
					select {
					case target <- line:
					default:
					}
				}
			}
			stop()
			_ = connection.Close()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

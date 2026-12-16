package compute

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"virtualization-platform/network-engine"
)

func TestCloudInitSeed(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	spec := VMImportSpec{Name: "Cloud", VCPUs: 2, MemoryMiB: 2048, DiskBus: DiskBusVirtIO, NetworkVLAN: 202,
		Source:    DiskImportSource{Name: "fresh.qcow2", Revision: strings.Repeat("a", 64), VirtualBytes: 4 << 30},
		CloudInit: CloudInit{Hostname: "cloudtest", Username: "testuser", SSHKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), Address: "192.0.2.2/24", DNS: "192.0.2.1"}}
	id := NewID()
	if !spec.Valid(id) {
		t.Fatal("valid cloud import rejected")
	}
	docker := spec
	docker.CloudInit.Docker = true
	d := docker.Definition(id)
	seed, err := d.cloudSeed()
	if err != nil || !docker.Valid(id) || !d.GuestAgentEnabled || !strings.Contains(string(seed["user-data"]), "docker.io") || !strings.Contains(string(seed["user-data"]), "qemu-guest-agent") {
		t.Fatal("missing Docker cloud profile", err)
	}
	docker.NetworkVLAN = 0
	if docker.Valid(id) {
		t.Fatal("Docker without networking")
	}
	vm := spec.Definition(id)
	files, err := vm.cloudSeed()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(files["network-config"]), network.MAC(id)) || !strings.Contains(string(files["user-data"]), spec.CloudInit.SSHKey) || !strings.Contains(string(files["meta-data"]), id) {
		t.Fatal("incomplete seed")
	}
	encoded, err := json.Marshal(vm)
	var roundtrip Definition
	if err != nil || json.Unmarshal(encoded, &roundtrip) != nil || vm != roundtrip {
		t.Fatal("definition did not round-trip")
	}
	spec.Source.Name = "unknown.vmdk"
	if spec.Valid(id) {
		t.Fatal("cloud profile allowed for unapproved format")
	}
	spec.Source.Name = "fresh.raw"
	spec.NetworkVLAN = 0
	if spec.Valid(id) {
		t.Fatal("static configuration without an adapter")
	}
	spec.CloudInit.Address = ""
	spec.CloudInit.DNS = ""
	if !spec.Valid(id) {
		t.Fatal("default network rejected")
	}
	spec.CloudInit.SSHKey = "command=echo " + spec.CloudInit.SSHKey
	if spec.Valid(id) {
		t.Fatal("SSH options accepted")
	}
}

func TestNativeCloudInitImport(t *testing.T) {
	source := os.Getenv("BBHYPER_TEST_CLOUD_QCOW2")
	if source == "" {
		t.Skip("requires a fresh Ubuntu cloud disk and isolated network namespace")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	run := func(name string, args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(ctx, name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", name, err, out)
		}
	}
	dir, defs, storage, groups := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	key := filepath.Join(dir, "SeedKey")
	run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key)
	public, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	vm := Definition{Version: Version, ID: NewID(), Name: "Cloud guest", VCPUs: 2, MemoryMiB: 2048, DiskBus: DiskBusVirtIO, NetworkVLAN: 202,
		CloudInit: CloudInit{Hostname: "cloudtest", Username: "testuser", SSHKey: strings.Join(strings.Fields(string(public))[:2], " "), Address: "192.0.2.2/24", DNS: "192.0.2.1"}}
	if file := os.Getenv("BBHYPER_TEST_ADDRESS_OUTPUT"); file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var reserved CloudInit
		if err := json.Unmarshal(data, &reserved); err != nil || reserved.Address != "192.0.2.20/24" || reserved.Gateway != "192.0.2.1" || reserved.DNS != "192.0.2.1" || reserved.Hostname != "cloudtest" || reserved.Username != "testuser" || reserved.Docker {
			t.Fatal("missing or unexpected reservation from the provisioning queue")
		}
		reserved.SSHKey = vm.CloudInit.SSHKey
		vm.CloudInit = reserved
	}
	address := strings.SplitN(vm.CloudInit.Address, "/", 2)[0]
	if err := network.Define(groups, network.PortGroup{VLAN: 202, Name: "Cloud lab"}); err != nil {
		t.Fatal(err)
	}
	group, err := network.Group(groups, 202)
	if err != nil {
		t.Fatal(err)
	}
	vm.NetworkGeneration = group.Generation
	tap := network.TapName(vm.ID)
	run("ip", "tuntap", "add", "dev", tap, "mode", "tap")
	run("ip", "addr", "add", "192.0.2.1/24", "dev", tap)
	run("ip", "link", "set", tap, "up")
	var previous Definition
	for i := 0; i < 2; i++ {
		machine, err := importLocalVM(ctx, vm, source, "qcow2", defs, storage, groups)
		if err != nil {
			t.Fatal(err)
		}
		if i != 0 && machine != previous {
			t.Fatal("import retry changed definition")
		}
		previous = machine
		state := filepath.Join(storage, "private", "bbhyper-guest-"+vm.ID)
		runtime := t.TempDir()
		guest, stop := context.WithTimeout(ctx, 115*time.Second)
		done := make(chan error, 1)
		go func() { done <- launch(guest, machine, state, runtime, dir, "kvm") }()
		check := `set -eu
 test "$(hostname)" = cloudtest
 test "$(id -un)" = testuser
 ip -4 -o addr | grep -F '` + vm.CloudInit.Address + `'
 resolvectl dns | grep -F '192.0.2.1'
 test -f /var/lib/cloud/instance/boot-finished
 sudo -n true
 `
		if vm.CloudInit.Gateway != "" {
			check += "ip route show default | grep -F 'via 192.0.2.1'\n"
		}
		if i == 0 {
			check += "echo retained > ~/proof; echo '# retained' >> ~/.ssh/authorized_keys"
		} else {
			check += "grep -Fx retained ~/proof && grep -Fx '# retained' ~/.ssh/authorized_keys"
		}
		var last []byte
		for {
			attempt, end := context.WithTimeout(guest, 7*time.Second)
			last, err = exec.CommandContext(attempt, "ssh", "-i", key, "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes", "-o", "ConnectTimeout=3", "-o", "StrictHostKeyChecking=accept-new", "-o", "UserKnownHostsFile="+filepath.Join(dir, "hosts"), "testuser@"+address, check).CombinedOutput()
			end()
			if err == nil {
				break
			}
			select {
			case err := <-done:
				stop()
				t.Fatalf("guest exit %v: %s", err, last)
			case <-guest.Done():
				stop()
				<-done
				t.Fatalf("cloud boot: %s", last)
			case <-time.After(2 * time.Second):
			}
		}
		run("ssh", "-i", key, "-o", "BatchMode=yes", "-o", "UserKnownHostsFile="+filepath.Join(dir, "hosts"), "testuser@"+address, "sudo -n systemd-run --on-active=2s /usr/bin/systemctl poweroff")
		err = <-done
		stop()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("cloud-init boot %d confirmed", i+1)
	}
}

// Boot an unmodified cloud image with the production NoCloud seed. User-mode
// networking gives this disposable guest package access without a host bridge.
func TestCloudDockerBoot(t *testing.T) {
	source := os.Getenv("BBHYPER_TEST_DOCKER_QCOW2")
	if source == "" {
		t.Skip("requires signed Ubuntu cloud image and KVM")
	}
	// Cold guest downloads include containerd and Docker, sometimes on a
	// heavily rate-limited Ubuntu mirror. Still bound the full boot and test.
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Minute)
	defer cancel()
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	vm := Definition{ID: NewID(), GuestAgentEnabled: true, NetworkVLAN: 1,
		CloudInit: CloudInit{Docker: true, Hostname: "dockertest", Username: "testuser", SSHKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))}}
	dir := t.TempDir()
	disk, socket := filepath.Join(dir, "disk.qcow2"), filepath.Join(dir, "guest-agent.sock")
	if out, err := exec.CommandContext(ctx, "qemu-img", "create", "-f", "qcow2", "-F", "qcow2", "-b", source, disk, "10G").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	args, cleanup, err := vm.attachCloudSeed(ctx, dir, []string{
		"-machine", "q35,accel=kvm", "-cpu", "host", "-m", "2048", "-smp", "2", "-display", "none", "-no-reboot",
		"-serial", "file:" + filepath.Join(dir, "boot.log"), "-drive", "file=" + disk + ",format=qcow2,if=virtio",
		"-nic", "user,model=virtio-net-pci", "-device", "virtio-serial-pci", "-chardev", "socket,id=ga,path=" + socket + ",server=on,wait=off",
		"-device", "virtserialport,chardev=ga,name=org.qemu.guest_agent.0"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	proc := exec.CommandContext(ctx, "qemu-system-x86_64", args...)
	proc.Stderr = os.Stderr
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = proc.Wait() }()
	list := DockerRequest{Action: "list"}
	for {
		res, err := dockerViaAgent(ctx, socket, list)
		if err == nil && !res.Failed {
			break
		}
		select {
		case <-ctx.Done():
			log, _ := os.ReadFile(filepath.Join(dir, "boot.log"))
			if len(log) > 3200 {
				log = log[len(log)-3200:]
			}
			t.Fatalf("Docker installation failed: %v %s", err, log)
		case <-time.After(4 * time.Second):
		}
	}
	// Make a local image from the guest's own executable and libraries. This
	// avoids depending on registry rate limits or an unverified external image.
	err = withManagedGuestAgent(ctx, socket, func(a *guestAgent) error {
		return verifyRestoreApplication(ctx, a, "/bin/sh", []string{"-ec",
			"tar -chC / usr/bin/sleep lib/x86_64-linux-gnu/libc.so.6 lib64/ld-linux-x86-64.so.2 | docker import --change 'CMD [\"/usr/bin/sleep\",\"3600\"]' - bbh-cloud:local"})
	})
	if err != nil {
		t.Fatal(err)
	}
	run := func(r DockerRequest) DockerResult {
		res, err := dockerViaAgent(ctx, socket, r)
		if err != nil || res.Failed {
			t.Fatalf("%s: %v %s", r.Action, err, res.Output)
		}
		return res
	}
	images := DockerRequest{Action: "images"}
	cached := run(images).Images
	if len(cached) != 1 || cached[0].Repository != "bbh-cloud" || cached[0].Tag != "local" {
		t.Fatal(cached)
	}
	run(DockerRequest{Action: "create", Image: cached[0].ID, Name: "cloud-test", Port: 8080, Target: 80, Volume: "cloud-data", Mount: "/data", Environment: "TZ=Europe/Copenhagen", CPUPercent: 50, MemoryMiB: 64})
	err = withManagedGuestAgent(ctx, socket, func(a *guestAgent) error {
		return verifyRestoreApplication(ctx, a, "/bin/sh", []string{"-ec",
			`test "$(docker inspect --format '{{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}' cloud-test)" = "500000000 67108864"`})
	})
	if err != nil {
		t.Fatal("Docker limits in guest", err)
	}
	items := run(list).Containers
	if len(items) != 1 || items[0].State != "running" || items[0].Names != "cloud-test" {
		t.Fatal(items)
	}
	removeImage := DockerRequest{Action: "remove-image", ID: cached[0].ID}
	if result, err := dockerViaAgent(ctx, socket, removeImage); err != nil || !result.Failed {
		t.Fatal("expected Docker to reject removal while in use", err)
	}
	run(DockerRequest{Action: "stop", ID: items[0].ID})
	run(DockerRequest{Action: "remove", ID: items[0].ID})
	if len(run(list).Containers) != 0 {
		t.Fatal("container retained")
	}
	run(removeImage)
	if len(run(images).Images) != 0 {
		t.Fatal("image retained")
	}
}

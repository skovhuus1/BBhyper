package compute

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestUbuntuReceiptsRequireCorrectStageAndSecret(t *testing.T) {
	dir := t.TempDir()
	proof := strings.Repeat("a", 64)
	wrong := strings.Repeat("b", 64)
	if err := writeUbuntuReceipt(dir, ubuntuAttempt, proof); err != nil {
		t.Fatal(err)
	}
	if err := collectUbuntuReceipt(strings.NewReader(ubuntuBoot+" "+proof+"\n"), dir, ubuntuInstall, proof); err == nil {
		t.Fatal("boot receipt was accepted during the installer stage")
	}
	if err := collectUbuntuReceipt(strings.NewReader(ubuntuInstall+" "+wrong+"\n"), dir, ubuntuInstall, proof); err == nil {
		t.Fatal("receipt from another VM was accepted")
	}
	if state, err := ubuntuProgress(dir, proof); state != UbuntuInstalling || err != nil {
		t.Fatalf("unexpected stage after invalid receipts: %s, %v", state, err)
	}
	if err := collectUbuntuReceipt(strings.NewReader(ubuntuInstall+" "+proof+"\n"), dir, ubuntuInstall, proof); err != nil {
		t.Fatal(err)
	}
	if state, err := ubuntuProgress(dir, proof); state != UbuntuBooting || err != nil {
		t.Fatalf("install exit was mistaken for a verified boot: %s, %v", state, err)
	}
	if err := collectUbuntuReceipt(strings.NewReader(ubuntuBoot+" "+proof+"\n"), dir, ubuntuBoot, proof); err != nil {
		t.Fatal(err)
	}
	if state, err := ubuntuProgress(dir, proof); state != UbuntuVerified || err != nil {
		t.Fatalf("verification was not persisted: %s, %v", state, err)
	}
}

func TestUbuntuAutoinstallDoesNotOverwriteAnExistingDisk(t *testing.T) {
	dir := t.TempDir()
	proof := strings.Repeat("a", 64)
	disk := filepath.Join(dir, "disk.qcow2")
	const original = "a prior disk"
	if err := os.WriteFile(disk, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	err := launchUbuntu(t.Context(), Definition{}, ubuntuCredentialData{Proof: proof}, dir, dir, dir, "tcg")
	if err == nil || !strings.Contains(err.Error(), "new guest disk") {
		t.Fatalf("pre-existing disk was accepted: %v", err)
	}
	if err := writeUbuntuReceipt(dir, ubuntuAttempt, proof); err != nil {
		t.Fatal(err)
	}
	err = launchUbuntu(t.Context(), Definition{}, ubuntuCredentialData{Proof: proof}, dir, dir, dir, "tcg")
	if err == nil || !strings.Contains(err.Error(), "already attempted") {
		t.Fatalf("an unverified previous install could retry destructively: %v", err)
	}
	if body, err := os.ReadFile(disk); err != nil || string(body) != original {
		t.Fatalf("existing disk was modified: %v", err)
	}
}

func TestUbuntuProfileCredentialIsPrivateAndIdempotent(t *testing.T) {
	dir := t.TempDir()
	profile := UbuntuProfile{Hostname: "bbhyper-test", Username: "ubuntuqa",
		PasswordHash: "$6$testsalt$" + strings.Repeat("A", 86)}
	id := NewID()
	if err := SaveUbuntuProfile(dir, id, profile); err != nil {
		t.Fatal(err)
	}
	first, err := loadUbuntuCredential(ubuntuCredentialPath(dir, id))
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveUbuntuProfile(dir, id, profile); err != nil {
		t.Fatal(err)
	}
	second, err := loadUbuntuCredential(ubuntuCredentialPath(dir, id))
	if err != nil || first.Proof != second.Proof || second.Profile.Timezone != "Etc/UTC" {
		t.Fatalf("credential replay changed the proof: %v", err)
	}
	private := ubuntuCredentialPath(dir, id)
	if err := os.Chmod(private, 0440); err != nil {
		t.Fatal(err)
	}
	if _, err := loadUbuntuCredential(private); err == nil {
		t.Fatal("a group-readable source credential was accepted")
	}
	if copied, err := readUbuntuCredential(private, 0037); err != nil || copied.Proof != first.Proof {
		t.Fatalf("a private systemd credential copy was rejected: %v", err)
	}
	if err := os.Chmod(private, 0600); err != nil {
		t.Fatal(err)
	}
	profile.Username = "another"
	if err := SaveUbuntuProfile(dir, id, profile); err == nil {
		t.Fatal("changed credentials were allowed to replace a VM's installation profile")
	}
	profile.PasswordHash = "plaintext password"
	if _, err := profile.Normalize(); err == nil {
		t.Fatal("an unhashed password was accepted")
	}
}

func TestNativeUbuntuAutoinstall(t *testing.T) {
	image := os.Getenv("BBHYPER_TEST_UBUNTU_ISO")
	digest := os.Getenv("BBHYPER_TEST_UBUNTU_SHA256")
	if image == "" {
		t.Skip("run with a verified Ubuntu Server 24.04 ISO and Linux KVM")
	}
	device, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	device.Close()
	directory, err := os.MkdirTemp("", "bbh-ubuntu-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	media, err := os.MkdirTemp(filepath.Dir(image), ".bbh-ubuntu-media-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(media) })
	if err := os.Link(image, filepath.Join(media, filepath.Base(image))); err != nil {
		t.Fatal(err)
	}
	machine := Definition{Version: Version, ID: NewID(), Name: "Ubuntu automation probe", VCPUs: 2,
		MemoryMiB: 4096, DiskGiB: 16, ISO: filepath.Base(image), ISOSHA256: digest, UbuntuAutoinstall: true}
	if err := machine.Validate(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	password := exec.CommandContext(ctx, "/usr/bin/openssl", "passwd", "-6", "-stdin")
	password.Stdin = strings.NewReader(NewID() + "\n")
	hash, err := password.Output()
	if err != nil {
		t.Fatal(err)
	}
	profile := UbuntuProfile{Hostname: "bbhyper-ubuntu", Username: "bbhyperqa",
		Timezone: "Europe/Copenhagen", PasswordHash: strings.TrimSpace(string(hash))}
	profile, err = profile.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	credential := ubuntuCredentialData{Profile: profile, Proof: strings.Repeat("c", 64)}
	runtime := filepath.Join(directory, "run")
	if err := os.Mkdir(runtime, 0700); err != nil {
		t.Fatal(err)
	}
	serial := &ubuntuSerialCapture{}
	child, cancelChild := context.WithCancel(ctx)
	defer cancelChild()
	go captureUbuntuSerial(child, filepath.Join(runtime, "serial.sock"), serial)
	exited := make(chan error, 1)
	go func() { exited <- launchUbuntu(child, machine, credential, directory, runtime, media, "kvm") }()
	var phase string
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for phase != UbuntuVerified {
		select {
		case err := <-exited:
			t.Fatalf("Ubuntu VM exited during %s: %v\n%s", phase, err, serial.tail(credential))
		case <-ctx.Done():
			t.Fatalf("Ubuntu installation timed out during %s\n%s", phase, serial.tail(credential))
		case <-ticker.C:
			current, err := ubuntuProgress(directory, credential.Proof)
			if err != nil || current == UbuntuFailed {
				t.Fatalf("Ubuntu installer failed: %v\n%s", err, serial.tail(credential))
			}
			if current != phase {
				t.Logf("Ubuntu installation phase: %s", current)
				phase = current
			}
		}
	}
	socket := filepath.Join(runtime, "qmp.sock")
	assertReleasedISO(t, ctx, socket, filepath.Join(media, machine.ISO))
	state, err := State(ctx, socket)
	if err != nil || !state.Running {
		t.Fatalf("verified guest is not running from its installed disk: %v %v", state, err)
	}
	cancelChild()
	<-exited
	cancelRestart, stop := context.WithCancel(ctx)
	defer stop()
	restarted := make(chan error, 1)
	runtime = filepath.Join(directory, "next-run")
	if err := os.Mkdir(runtime, 0700); err != nil {
		t.Fatal(err)
	}
	missingMedia := filepath.Join(directory, "unavailable-installation-media")
	go func() {
		restarted <- launchUbuntu(cancelRestart, machine, credential, directory, runtime, missingMedia, "kvm")
	}()
	for {
		state, err := State(ctx, filepath.Join(runtime, "qmp.sock"))
		if err == nil && state.Running {
			testSocket := filepath.Join(runtime, "qmp.sock")
			assertReleasedISO(t, ctx, testSocket, filepath.Join(media, machine.ISO))
			break
		}
		select {
		case err := <-restarted:
			t.Fatalf("verified guest could not restart without its ISO: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	stop()
	<-restarted
	t.Log("BBHYPER_UBUNTU_AUTOINSTALL_OK verified disk boot, profile and restart without ISO")
}

type ubuntuSerialCapture struct {
	mutex sync.Mutex
	bytes []byte
}

func (s *ubuntuSerialCapture) Write(body []byte) (int, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.bytes = append(s.bytes, body...)
	const maxConsole = 48 * 1024
	if overflow := len(s.bytes) - maxConsole; overflow > 0 {
		s.bytes = append(s.bytes[:0], s.bytes[overflow:]...)
	}
	return len(body), nil
}

func (s *ubuntuSerialCapture) tail(credential ubuntuCredentialData) string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return strings.NewReplacer(credential.Proof, "[receipt]", credential.Profile.PasswordHash, "[guest hash]").Replace(string(s.bytes))
}

func captureUbuntuSerial(ctx context.Context, socket string, target io.Writer) {
	for ctx.Err() == nil {
		connection, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
		if err == nil {
			stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
			_, _ = io.Copy(target, connection)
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

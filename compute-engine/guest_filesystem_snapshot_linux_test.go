package compute

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNativeGuestFilesystemSnapshot(t *testing.T) {
	image := os.Getenv("BBHYPER_TEST_FILESYSTEM_GUEST")
	if image == "" {
		t.Skip("requires a guest fixture with a mounted ext4 test disk")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	paths, err := os.MkdirTemp("", "bbh-fs-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(paths)
	raw := filepath.Join(paths, "data.raw")
	disk := filepath.Join(paths, "disk.qcow2")
	monitor := filepath.Join(paths, "qmp.sock")
	run := func(name string, args ...string) {
		t.Helper()
		if output, err := exec.CommandContext(ctx, name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", name, err, output)
		}
	}
	run(imageTool, "create", "-f", "raw", raw, "64M")
	run("mkfs.ext4", "-F", "-q", raw)
	run(imageTool, "convert", "-f", "raw", "-O", "qcow2", raw, disk)
	vm := Definition{Version: Version, ID: NewID(), Name: "Filesystem snapshot fixture",
		VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, GuestAgentEnabled: true}
	args, err := qemuArguments(vm, disk, monitor, image, "tcg")
	if err != nil {
		t.Fatal(err)
	}
	serial := slices.Index(args, "-serial")
	if serial < 0 {
		t.Fatal("QEMU arguments did not contain a serial console")
	}
	console := filepath.Join(paths, "boot.log")
	args[serial+1] = "file:" + console
	guest, err := startQEMU(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	exit := make(chan error, 1)
	go func() {
		exit <- guest.Wait()
		close(exit)
	}()
	defer func() {
		_ = guest.Process.Kill()
		<-exit
		if t.Failed() {
			output, err := os.ReadFile(console)
			if err == nil && len(output) > 0 {
				t.Logf("guest serial console:\n%s", output)
			}
		}
	}()

	ready, stop := context.WithTimeout(ctx, 40*time.Second)
	defer stop()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	socket := guestAgentSocket(monitor)
	for {
		if err = withManagedGuestAgent(ready, socket, func(agent *guestAgent) error {
			return agent.call("guest-ping", nil, nil)
		}); err == nil {
			break
		}
		select {
		case <-ready.Done():
			t.Fatalf("guest agent did not respond: %v", err)
		case <-ticker.C:
		}
	}

	request, abort := context.WithCancel(ctx)
	defer abort()
	err = withManagedGuestAgent(request, socket, func(agent *guestAgent) error {
		var count int
		if err := agent.call("guest-fsfreeze-freeze-list", map[string][]string{"mountpoints": {"/bbh-data"}}, &count); err != nil {
			return err
		}
		if count != 1 {
			t.Fatalf("froze %d filesystems, want exactly one ext4 mount", count)
		}
		requireFixtureFreezeStatus(t, agent, "frozen")
		return withMonitor(request, monitor, func(m *qmp) error {
			return m.callWith("blockdev-snapshot-internal-sync", map[string]string{
				"device": systemDiskNode,
				"name":   "bbh-filesystem-proof",
			}, nil)
		})
	})
	if err != nil {
		t.Fatalf("take snapshot while guest is frozen: %v", err)
	}
	abort()

	// Thaw on a new agent connection after the request context has ended.
	cleanup, finish := context.WithTimeout(context.WithoutCancel(request), 6*time.Second)
	defer finish()
	err = withManagedGuestAgent(cleanup, socket, func(agent *guestAgent) error {
		requireFixtureFreezeStatus(t, agent, "frozen")
		var count int
		if err := agent.call("guest-fsfreeze-thaw", nil, &count); err != nil {
			return err
		}
		if count != 1 {
			t.Fatalf("thawed %d filesystems, want exactly one ext4 mount", count)
		}
		requireFixtureFreezeStatus(t, agent, "thawed")
		return verifyRestoreApplication(cleanup, agent, "/bin/write-test-filesystem", nil)
	})
	if err != nil {
		t.Fatalf("thaw after cancel and write to the guest: %v", err)
	}
	if !tryGuestAgentShutdown(ctx, vm, monitor) {
		t.Fatal("guest did not accept shutdown")
	}
	select {
	case err := <-exit:
		if err != nil {
			t.Fatalf("QEMU exit after shutdown: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("guest did not stop")
	}

	saved := filepath.Join(paths, "snapshot.raw")
	run(imageTool, "convert", "-f", "qcow2", "-l", "snapshot.name=bbh-filesystem-proof", "-O", "raw", disk, saved)
	run(imageTool, "convert", "-f", "qcow2", "-O", "raw", disk, raw)
	for _, proof := range []struct{ path, want string }{{saved, "before snapshot"}, {raw, "after snapshot"}} {
		output, err := exec.CommandContext(ctx, "debugfs", "-R", "cat /proof", proof.path).Output()
		if err != nil || strings.TrimSpace(string(output)) != proof.want {
			t.Fatalf("check filesystem %s: got %q, want %q (%v)", filepath.Base(proof.path), output, proof.want, err)
		}
	}
}

func requireFixtureFreezeStatus(t *testing.T, agent *guestAgent, wanted string) {
	t.Helper()
	var status string
	if err := agent.call("guest-fsfreeze-status", nil, &status); err != nil || status != wanted {
		t.Fatalf("guest filesystem status %q, want %q: %v", status, wanted, err)
	}
}

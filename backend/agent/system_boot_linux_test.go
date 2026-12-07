package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestNativeBootControlWithoutSystemBus(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_BOOT_CONTROL") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux host with systemd")
	}
	dir, err := os.MkdirTemp("/var/lib", "bbhyper-test-boot-control-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+filepath.Join(dir, "no-system-bus"))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	legacy := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--wait", "--pipe", "--collect", "/usr/bin/true")
	if output, err := legacy.CombinedOutput(); err == nil || !strings.Contains(string(output), "Failed to connect") {
		t.Fatalf("the legacy launcher unexpectedly used a system bus: %s (%v)", output, err)
	}
	input := []byte("{\"approved\":true}\n")
	result, diagnostic, err := runSystemBootService(ctx, dir, input, "/usr/bin/cat")
	if err != nil || string(result) != string(input) || diagnostic != "" {
		t.Fatalf("oneshot did not return its full response: %q, %q, %v", result, diagnostic, err)
	}
	_, diagnostic, err = runSystemBootService(ctx, dir, nil, "/usr/bin/sh", "-c", "echo 'test failure' >&2; exit 7")
	if err == nil || diagnostic != "test failure" {
		t.Fatalf("oneshot did not preserve the failure diagnostic: %q, %v", diagnostic, err)
	}
	result, diagnostic, err = runLocalSystemService(ctx, dir, nil, 5*time.Second, &systemServiceSandbox{}, "/usr/bin/printf", "tracking-ready")
	if err != nil || string(result) != "tracking-ready" || diagnostic != "" {
		t.Fatalf("read-only oneshot did not return its full response without D-Bus: %q, %q, %v", result, diagnostic, err)
	}
	sandbox := &systemServiceSandbox{privateTmp: true, resultLimit: 32 << 10}
	result, diagnostic, err = runLocalSystemService(ctx, dir, nil, 5*time.Second, sandbox, "/usr/bin/sh", "-ec",
		"mktemp /tmp/bbh-inspect.XXXXXX >/dev/null; printf '%016000d' 0")
	if err != nil || string(result) != strings.Repeat("0", 16000) || diagnostic != "" {
		t.Fatalf("disk analysis transport did not return its full response: %d bytes, %q, %v", len(result), diagnostic, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("oneshot transport left staging files: %v, %v", entries, err)
	}
}

func TestNativeCancelledRecoveryWorkerStops(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_BOOT_CONTROL") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux host with systemd")
	}
	dir, err := os.MkdirTemp("/var/lib", "bbhyper-test-cancel-recovery-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+filepath.Join(dir, "no-system-bus"))
	worker, cancel := context.WithCancel(t.Context())
	defer cancel()
	pidPath := filepath.Join(dir, "pid")
	result := make(chan error, 1)
	go func() {
		_, _, err := runLocalSystemService(worker, dir, nil, 25*time.Second,
			&systemServiceSandbox{stopOnCancel: true, writablePaths: []string{dir}},
			"/usr/bin/sh", "-ec", "printf '%s' \"$$\" > \"$1\"; exec /usr/bin/sleep 20", "worker", pidPath)
		result <- err
	}()
	start := time.NewTimer(5 * time.Second)
	defer start.Stop()
	poll := time.NewTicker(25 * time.Millisecond)
	defer poll.Stop()
	var pid int
	for pid == 0 {
		select {
		case <-start.C:
			t.Fatal("cancellable guest worker did not start")
		case err := <-result:
			t.Fatalf("guest worker stopped before cancellation: %v", err)
		case <-poll.C:
			data, _ := os.ReadFile(pidPath)
			pid, _ = strconv.Atoi(string(data))
		}
	}
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("the cancelled operation returned success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled operation did not return")
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("systemd left the cancelled worker alive: %v", err)
	}
}

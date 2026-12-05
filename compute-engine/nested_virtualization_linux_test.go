package compute

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeNestedVirtualization(t *testing.T) {
	image := os.Getenv("BBHYPER_TEST_NESTED_ISO")
	if image == "" {
		t.Skip("requires the nested KVM probe ISO")
	}
	if status := VMSupportedNestedVirtualization(); status != NestedReady {
		t.Fatalf("nested probe requires a KVM host capable of nesting: %s", status)
	}
	for _, test := range []struct {
		name    string
		enabled bool
		marker  string
	}{
		{"default", false, "BBHYPER_NESTED_CPU_HIDDEN"},
		{"enabled", true, "BBHYPER_NESTED_KVM_EXECUTED"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			vm := Definition{Version: Version, ID: NewID(), Name: "Nested KVM proof", VCPUs: 1, MemoryMiB: 384,
				DiskGiB: 1, ISO: filepath.Base(image), NestedVirtualization: test.enabled}
			ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
			var qemuErr error
			stopped := make(chan struct{})
			go func() {
				qemuErr = launch(ctx, vm, dir, dir, filepath.Dir(image), "kvm")
				close(stopped)
			}()
			defer func() { cancel(); <-stopped }()
			var serial net.Conn
			dial := net.Dialer{}
			for serial == nil {
				serial, _ = dial.DialContext(ctx, "unix", filepath.Join(dir, "serial.sock"))
				if serial != nil {
					break
				}
				select {
				case <-stopped:
					t.Fatalf("QEMU exited early: %v", qemuErr)
				case <-ctx.Done():
					t.Fatal("QEMU did not open its serial socket")
				case <-time.After(100 * time.Millisecond):
				}
			}
			defer serial.Close()
			defer context.AfterFunc(ctx, func() { _ = serial.Close() })()
			scanner := bufio.NewScanner(serial)
			var last string
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				if line == test.marker {
					t.Log(line)
					return
				}
				if strings.HasPrefix(line, "BBHYPER_NESTED_") {
					t.Fatalf("expected %s, got %s after %s", test.marker, line, last)
				}
				last = line
			}
			t.Fatalf("expected %s: %v after %s", test.marker, scanner.Err(), last)
		})
	}
}

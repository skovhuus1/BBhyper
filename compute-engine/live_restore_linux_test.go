package compute

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"virtualization-platform/backup-engine"
)

func TestReadOnlyRestoreGateway(t *testing.T) {
	source := bytes.Repeat([]byte{22, 33, 44, 55}, 1<<18)
	socket := filepath.Join(t.TempDir(), "source")
	listener, e := net.Listen("unix", socket)
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		c, e := listener.Accept()
		if e == nil {
			e = serveRestoreDisk(t.Context(), c, bytes.NewReader(source), uint64(len(source)))
		}
		done <- e
	}()
	r, e := openBackupNBD(t.Context(), socket, uint64(len(source)))
	if e != nil {
		t.Fatal(e)
	}
	dest := make([]byte, 8192)
	_, e = r.ReadAt(dest, 512)
	r.Close()
	if e != nil || !bytes.Equal(source[512:512+len(dest)], dest) {
		t.Fatalf("bad recovery read %v", e)
	}
	if e = <-done; e != nil && e != io.EOF {
		t.Fatal(e)
	}
}

func TestNativeLiveRestore(t *testing.T) {
	guest := os.Getenv("BBHYPER_LIVE_RESTORE_BOOT")
	if guest == "" {
		t.Skip("requires disposable QEMU guest")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 70*time.Second)
	defer cancel()
	work := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) {
		t.Helper()
		if out, e := exec.CommandContext(ctx, "qemu-img", args...).CombinedOutput(); e != nil {
			t.Fatal(e, string(out))
		}
	}
	dir := filepath.Join(work, "backup")
	must(os.Mkdir(dir, 0700))
	must(backup.Initialize(dir))
	repo, e := backup.OpenRepository(dir)
	must(e)
	defer repo.Close()
	raw := filepath.Join(work, "system")
	boot, e := os.ReadFile(guest)
	must(e)
	content := make([]byte, 32<<20)
	copy(content, boot)
	copy(content[len(content)-4096:], "last verified block")
	must(os.WriteFile(raw, content, 0600))
	receipt := writeChunkedRecoveryPoint(t, repo, NewID(), raw)
	p, e := repo.OpenPoint(receipt.Manifest.ID)
	must(e)
	defer p.Close()
	must(os.Remove(raw))
	target := filepath.Join(work, "vm")
	var serial net.Conn
	write := func(b byte) {
		t.Helper()
		must(serial.SetDeadline(time.Now().Add(10 * time.Second)))
		_, e := serial.Write([]byte{b})
		must(e)
		var ack [1]byte
		_, e = io.ReadFull(serial, ack[:])
		must(e)
		if ack[0] != b {
			t.Fatalf("guest write %x got %x", b, ack)
		}
	}
	err := runLiveRestore(ctx, p, target, 1, 128, 2<<20, liveRestoreHooks{
		before: func(path string) error {
			serial, e = net.Dial("unix", filepath.Join(path, "serial"))
			must(e)
			t.Cleanup(func() { serial.Close() })
			must(serial.SetDeadline(time.Now().Add(15 * time.Second)))
			var signal [1]byte
			_, e = io.ReadFull(serial, signal[:])
			must(e)
			if signal[0] != 0x42 {
				t.Fatal("boot failed")
			}
			write(0x35)
			return withMonitor(ctx, filepath.Join(path, "qmp"), func(m *qmp) error {
				var jobs []diskMirrorJob
				if err := m.call("query-jobs", &jobs); err != nil {
					return err
				}
				if len(jobs) != 1 || jobs[0].Status == "concluded" {
					t.Fatal("guest write occurred after streaming")
				}
				t.Log("guest booted and wrote during materialization")
				return m.callWith("block-job-set-speed", map[string]any{"device": "recover", "speed": 0}, nil)
			})
		},
		ready: func(path string) error {
			if _, e := os.Lstat(filepath.Join(path, "source")); !os.IsNotExist(e) {
				t.Fatal("source still attached")
			}
			write(0x57)
			return withMonitor(ctx, filepath.Join(path, "qmp"), func(m *qmp) error { return m.call("quit", nil) })
		},
	})
	must(err)
	disk := filepath.Join(target, "disk.qcow2")
	run("check", "-f", "qcow2", disk)
	run("convert", "-f", "qcow2", "-O", "raw", disk, raw)
	actual, e := os.ReadFile(raw)
	must(e)
	content[4096] = 0x57
	if !bytes.Equal(actual, content) {
		t.Fatal("guest data or untouched blocks differ")
	}
	if runLiveRestore(ctx, p, target, 1, 128, 0, liveRestoreHooks{}) == nil {
		t.Fatal("overwrote completed recovery")
	}
	t.Log("BBHYPER_LIVE_RESTORE_DETACHED_OK")
}

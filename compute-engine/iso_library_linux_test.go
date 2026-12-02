package compute

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestISOStoreConfinesPathsAndKeepsRevision(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	store := ISOStore{ID: "test-storage", Name: "Install images", Directory: root}
	folder := "Test Images"
	if err := os.Mkdir(filepath.Join(root, folder), 0755); err != nil {
		t.Fatal(err)
	}
	writeISO := func(file string, marker byte) {
		t.Helper()
		body := make([]byte, 17*2048)
		body[0] = marker
		copy(body[16*2048+1:], "CD001")
		if err := os.WriteFile(file, body, 0644); err != nil {
			t.Fatal(err)
		}
	}
	external := filepath.Join(outside, "outside.iso")
	writeISO(external, 'x')
	name := "Øvelse server.ISO"
	actual := filepath.Join(root, folder, name)
	writeISO(actual, 'a')
	if err := os.Symlink(external, filepath.Join(root, folder, "link.iso")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "shortcut")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(root, folder, "pipe.iso"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, folder, "invalid.iso"), []byte("not an ISO"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".catalog"), 0755); err != nil {
		t.Fatal(err)
	}
	writeISO(filepath.Join(root, ".catalog", "private.iso"), 'x')
	directory, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	fd, err := openISOComponents(int(directory.Fd()), folder+"/"+name, unix.O_PATH)
	if err != nil {
		t.Fatalf("open with the systemd-compatible traversal: %v", err)
	}
	unix.Close(fd)
	for _, candidate := range []string{"../outside.iso", "shortcut/outside.iso", folder + "/link.iso"} {
		if fd, err := openISOComponents(int(directory.Fd()), candidate, unix.O_PATH); err == nil {
			unix.Close(fd)
			t.Fatalf("the systemd-compatible traversal opened %q", candidate)
		}
	}
	browse := func(input ISOLibraryRequest) (ISOLibraryResult, error) {
		t.Helper()
		if !input.Valid() {
			return ISOLibraryResult{}, ErrISOSelection
		}
		result, err := browseISOStores(t.Context(), []ISOStore{store}, input)
		if err == nil && !result.Valid(input) {
			t.Fatalf("invalid response for %+v: %+v", input, result)
		}
		return result, err
	}
	initial, err := browse(ISOLibraryRequest{Store: store.ID})
	if err != nil || len(initial.Entries) != 1 || initial.Entries[0].Name != folder || !initial.Entries[0].Directory {
		t.Fatalf("unexpected root listing: %+v, %v", initial, err)
	}
	list, err := browse(ISOLibraryRequest{Store: store.ID, Folder: folder, Filter: "SERVER"})
	if err != nil || len(list.Entries) != 1 || list.Entries[0].Name != name || !list.Entries[0].ISO.Valid() ||
		list.Entries[0].Bytes != 17*2048 || list.Entries[0].Modified == "" {
		t.Fatalf("unexpected filtered listing: %+v, %v", list, err)
	}
	expected := list.Entries[0].ISO
	manual, err := browse(ISOLibraryRequest{FilePath: actual})
	if err != nil || manual.File == nil || manual.File.ISO != expected {
		t.Fatalf("the manual path did not resolve to the displayed ISO: %+v, %v", manual, err)
	}
	for _, invalid := range []ISOLibraryRequest{
		{FilePath: external}, {FilePath: filepath.Join(root, ".catalog", "private.iso")},
		{FilePath: filepath.Join(root, "shortcut", "outside.iso")}, {FilePath: filepath.Join(root, folder, "link.iso")},
		{FilePath: filepath.Join(root, folder, "pipe.iso")}, {Store: store.ID, Folder: "../private"},
	} {
		if result, err := browse(invalid); err == nil {
			t.Fatalf("unauthorized or unsafe lookup returned data: %+v, %+v", invalid, result)
		}
	}
	if _, err := browse(ISOLibraryRequest{FilePath: filepath.Join(root, folder, "invalid.iso")}); !errors.Is(err, ErrISOFileFormat) {
		t.Fatalf("invalid ISO descriptor returned %v", err)
	}
	file, _, err := openISOFromStore(store, expected.Path, expected.Revision)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	replacement := filepath.Join(root, folder, "replacement.iso")
	writeISO(replacement, 'b')
	if err := os.Rename(replacement, actual); err != nil {
		t.Fatal(err)
	}
	if _, err := browse(ISOLibraryRequest{Reference: expected}); !errors.Is(err, ErrISORevision) {
		t.Fatalf("the replaced ISO was accepted: %v", err)
	}
	var old [1]byte
	if _, err := file.ReadAt(old[:], 0); err != nil || old[0] != 'a' {
		t.Fatalf("the open descriptor changed to the replacement: %q, %v", old, err)
	}
	page := filepath.Join(root, "paging")
	if err := os.Mkdir(page, 0755); err != nil {
		t.Fatal(err)
	}
	for index := range isoPageSize + 2 {
		if err := os.WriteFile(filepath.Join(page, fmt.Sprintf("image-%03d.iso", index)), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	first, err := browse(ISOLibraryRequest{Store: store.ID, Folder: "paging"})
	if err != nil || len(first.Entries) != isoPageSize || first.Next == "" {
		t.Fatalf("unexpected first page: %d %q %v", len(first.Entries), first.Next, err)
	}
	last, err := browse(ISOLibraryRequest{Store: store.ID, Folder: "paging", After: first.Next})
	if err != nil || len(last.Entries) != 2 || last.Next != "" {
		t.Fatalf("unexpected final page: %+v %v", last, err)
	}
}

func TestNativeExternalISO(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_QEMU") != "1" {
		t.Skip("run with BBHYPER_TEST_QEMU=1 on Linux with QEMU and ISO tools")
	}
	dir := t.TempDir()
	sourceDir := t.TempDir()
	iso := filepath.Join(sourceDir, "Guest installer.iso")
	buildGuestISO(t, iso)
	initial, err := os.ReadFile(iso)
	if err != nil {
		t.Fatal(err)
	}
	shared := NewID()
	source := ISOStore{ID: "source", Name: "Source", Directory: sourceDir, SharedID: shared}
	target := ISOStore{ID: "target", Name: "Target", Directory: dir, SharedID: shared}
	if err := os.Link(iso, filepath.Join(dir, filepath.Base(iso))); err != nil {
		t.Fatal(err)
	}
	selected, err := resolveISOEntry(source, filepath.Base(iso), "")
	if err != nil {
		t.Fatal(err)
	}
	verified, err := verifySharedISO(t.Context(), []ISOStore{source}, ISOShareRequest{Source: selected.File.ISO})
	if err != nil {
		t.Fatal(err)
	}
	matched, err := verifySharedISO(t.Context(), []ISOStore{target}, ISOShareRequest{Match: verified.Fingerprint})
	if err != nil {
		t.Fatal(err)
	}
	file, entry, err := openISOFromStore(target, matched.File.Path, matched.File.Revision)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	disk := filepath.Join(dir, "disk.qcow2")
	if err := provisionDisk(ctx, disk, 1); err != nil {
		t.Fatal(err)
	}
	machine := Definition{Version: Version, ID: NewID(), Name: "External ISO", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1, ExternalISO: entry.ISO}
	socket := filepath.Join(dir, "qmp.sock")
	args, err := qemuArguments(machine, disk, socket, externalISODevicePath, "tcg")
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := startQEMU(ctx, args, file)
	if err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	defer func() { cancel(); <-exited }()
	for {
		state, err := State(ctx, socket)
		if err == nil && state.Running {
			break
		}
		select {
		case err := <-exited:
			exited <- err
			t.Fatalf("the QEMU guest exited first: %v", err)
		case <-ctx.Done():
			t.Fatal("QEMU monitor did not become ready")
		case <-time.After(100 * time.Millisecond):
		}
	}
	awaitGuestSerial(t, ctx, serialSocketForMonitor(socket))
	if _, err := ejectISOWithReference(ctx, socket, externalISODevicePath, strings.Repeat("0", 64)); !errors.Is(err, ErrMediaMismatch) {
		t.Fatalf("the wrong external medium could be ejected: %v", err)
	}
	for range 2 {
		state, err := ejectISOWithReference(ctx, socket, externalISODevicePath, entry.ISO.Revision)
		if err != nil || !state.Running {
			t.Fatalf("external ISO ejection or replay failed: %+v, %v", state, err)
		}
	}
	assertReleasedISO(t, ctx, socket, externalISODevicePath)
	if err := withMonitor(ctx, socket, func(monitor *qmp) error {
		id, err := verifyExternalISOFD(monitor, entry.ISO.Revision)
		if err == nil && id != 0 {
			return errors.New("QEMU retained the external ISO descriptor")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(iso)
	if err != nil || !bytes.Equal(original, initial) {
		t.Fatalf("the original external ISO did not survive ejection: %v", err)
	}
	t.Log("Booted a BIOS probe from the verified destination ISO, ejected it twice without restarting and verified that QEMU released its descriptor.")
}

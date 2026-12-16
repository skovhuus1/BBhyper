package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestMountedArchiveRoundTrip(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_EXPORT_MOUNT") != "1" {
		t.Skip("requires private disposable mount namespace")
	}
	ctx := t.Context()
	source, _ := newChunkTestRepository(t)
	target, _ := newChunkTestRepository(t)
	data := bytes.Repeat([]byte("disposable test point: encrypted"), 512)
	disk := make([]byte, DiskChunkBytes+512)
	copy(disk, data)
	point := publishChunkTestPoint(t, source, chunkTestFull, bytes.NewReader(disk), uint64(len(disk)), nil, nil)
	key := filepath.Join(t.TempDir(), "archive.key")
	if _, err := GenerateOffsiteRecoveryKey(key); err != nil {
		t.Fatal(err)
	}
	mount := t.TempDir()
	mountVolume := func() string {
		t.Helper()
		if err := unix.Mount("tmpfs", mount, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "size=64m,mode=0700"); err != nil {
			t.Fatal(err)
		}
		dir, err := os.Open(mount)
		if err != nil {
			t.Fatal(err)
		}
		defer dir.Close()
		id, err := ArchiveMountID(mount)
		if err != nil || id != archiveMountID(dir) {
			t.Fatal(id, err)
		}
		return id
	}
	id := mountVolume()
	defer func() { _ = unix.Unmount(mount, 0) }()
	export := func(ctx context.Context, digest string) (OffsiteImportReceipt, error) {
		return ExportMountedArchive(ctx, source, mount, id, key, chunkTestFull, digest)
	}
	if _, err := export(ctx, strings.Repeat("0", 64)); !errors.Is(err, ErrIntegrity) {
		t.Fatal("wrong manifest", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := export(canceled, point.SHA256); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation", err)
	}
	for _, again := range []bool{false, true} {
		r, err := export(ctx, point.SHA256)
		if err != nil || r.Reused != again || r.ManifestSHA256 != point.SHA256 {
			t.Fatal(r, err)
		}
	}
	archive := filepath.Join(mount, chunkTestFull+".bbh.age")
	encoded, err := os.ReadFile(archive)
	if err != nil || len(encoded) == 0 || bytes.Contains(encoded, data) {
		t.Fatal("invalid encrypted file", err)
	}
	if _, err := ImportOffsiteArchive(ctx, target, archive, key, chunkTestFull, point.SHA256); err != nil {
		t.Fatal(err)
	}
	restored, err := target.OpenPoint(chunkTestFull)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if err := restored.Verify(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(archive, int64(len(encoded)-1)); err != nil {
		t.Fatal(err)
	}
	if _, err := export(ctx, point.SHA256); !errors.Is(err, ErrIntegrity) {
		t.Fatal("damaged archive accepted", err)
	}
	if err := unix.Unmount(mount, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := export(ctx, point.SHA256); err == nil {
		t.Fatal("missing mount accepted")
	}
	if files, err := os.ReadDir(mount); err != nil || len(files) != 0 {
		t.Fatal("host directory changed", err)
	}
	if mountVolume() == id {
		t.Fatal("fixture reused mount id")
	}
	if _, err := export(ctx, point.SHA256); err == nil {
		t.Fatal("new mount accepted")
	}
}

func TestSequentialArchiveRoundTrip(t *testing.T) {
	ctx := t.Context()
	source, _ := newChunkTestRepository(t)
	target, _ := newChunkTestRepository(t)
	data := bytes.Repeat([]byte("private disk data"), 512)
	disk := make([]byte, DiskChunkBytes+512)
	copy(disk, data)
	point := publishChunkTestPoint(t, source, chunkTestFull, bytes.NewReader(disk), uint64(len(disk)), nil, nil)
	key := filepath.Join(t.TempDir(), "archive.key")
	if _, err := GenerateOffsiteRecoveryKey(key); err != nil {
		t.Fatal(err)
	}
	r, w := io.Pipe()
	defer r.Close()
	go func() { w.CloseWithError(WriteArchiveStream(ctx, source, w, key, chunkTestFull, point.SHA256)) }()
	raw, err := io.ReadAll(r)
	if err != nil || len(raw) < 2 || bytes.Contains(raw, data) {
		t.Fatal("invalid encrypted stream", err)
	}
	read := func(repo *Repository, b []byte, hash string) (OffsiteImportReceipt, error) {
		return ReadArchiveStream(ctx, repo, io.LimitReader(bytes.NewReader(b), int64(len(b))), key, chunkTestFull, hash)
	}
	if _, err := read(nil, raw, point.SHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := read(nil, raw, strings.Repeat("0", 64)); err == nil {
		t.Fatal("wrong manifest accepted")
	}
	broken := bytes.Clone(raw)
	broken[len(raw)/2] ^= 1
	for _, bad := range [][]byte{raw[:len(raw)-1], broken, append(bytes.Clone(raw), raw...)} {
		if _, err := read(target, bad, point.SHA256); err == nil {
			t.Fatal("invalid stream accepted")
		}
		if p, err := target.OpenPoint(chunkTestFull); err == nil {
			p.Close()
			t.Fatal("partial point published")
		}
	}
	for _, again := range []bool{false, true} {
		receipt, err := read(target, raw, point.SHA256)
		if err != nil || receipt.Reused != again {
			t.Fatal(receipt, err)
		}
	}
	restored, err := target.OpenPoint(chunkTestFull)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if err := restored.Verify(ctx); err != nil {
		t.Fatal(err)
	}
}

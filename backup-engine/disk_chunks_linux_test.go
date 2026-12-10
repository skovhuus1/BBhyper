package backup

import (
	"archive/tar"
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

const (
	chunkTestVM     = "9ee554da-c49b-44c8-8ee8-8674f7bd4c01"
	chunkTestFull   = "9ee554da-c49b-44c8-8ee8-8674f7bd4c02"
	chunkTestDelta  = "9ee554da-c49b-44c8-8ee8-8674f7bd4c03"
	chunkTestFailed = "9ee554da-c49b-44c8-8ee8-8674f7bd4c04"
)

type observedDisk struct {
	reader *bytes.Reader
	offset []int64
}

func (d *observedDisk) ReadAt(buf []byte, offset int64) (int, error) {
	d.offset = append(d.offset, offset)
	return d.reader.ReadAt(buf, offset)
}

func TestChunkedDiskBackup(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the backup repository requires root-owned files")
	}
	ctx := t.Context()
	repository, path := newChunkTestRepository(t)

	source := make([]byte, 3*DiskChunkBytes+512)
	copy(source[:DiskChunkBytes], bytes.Repeat([]byte{27}, DiskChunkBytes))
	copy(source[DiskChunkBytes:2*DiskChunkBytes], source[:DiskChunkBytes])
	source[len(source)-1] = 'x'
	full := publishChunkTestPoint(t, repository, chunkTestFull, &observedDisk{reader: bytes.NewReader(source)}, uint64(len(source)), nil, nil)
	base, err := repository.OpenPoint(full.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	if err := base.Verify(ctx); err != nil {
		t.Fatal(err)
	}
	count, compressed := testChunkStorage(t, path)
	if count != 3 || compressed >= int64(len(source)) {
		t.Fatalf("full backup stored %d objects and %d bytes", count, compressed)
	}

	// Both changed writes land in one chunk. The final partial chunk and
	// the first occurrence of the duplicated block remain unchanged.
	current := bytes.Clone(source)
	clear(current[DiskChunkBytes : 2*DiskChunkBytes])
	current[DiskChunkBytes+512] = 'y'
	disk := &observedDisk{reader: bytes.NewReader(current)}
	ranges := []DiskRange{
		{Offset: DiskChunkBytes, Length: DiskChunkBytes - 512},
		{Offset: 2*DiskChunkBytes - 512, Length: 512},
	}
	delta := publishChunkTestPoint(t, repository, chunkTestDelta, disk, uint64(len(current)), base, ranges)
	if !slices.Equal(disk.offset, []int64{DiskChunkBytes}) {
		t.Fatalf("incremental backup read offsets %v", disk.offset)
	}
	if count, _ := testChunkStorage(t, path); count != 4 {
		t.Fatalf("incremental backup stored %d objects, want four shared objects", count)
	}
	restored, err := repository.OpenPoint(delta.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	file, err := restored.MaterializeChunkedDisk(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil || !bytes.Equal(data, current) {
		t.Fatalf("restored disk differs from source: %v", err)
	}
	if _, err := file.WriteAt([]byte("fail"), 0); err == nil {
		t.Fatal("materialized disk is writable")
	}

	destination, err := os.CreateTemp(t.TempDir(), "existing-raw-")
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	if _, err := destination.Write(bytes.Repeat([]byte{0xff}, len(current))); err != nil {
		t.Fatal(err)
	}
	if err := restored.RestoreChunkedDisk(ctx, destination); err != nil {
		t.Fatal(err)
	}
	if _, err := destination.ReadAt(data, 0); err != nil || !bytes.Equal(data, current) {
		t.Fatalf("direct restore retained old bytes or changed the final block: %v", err)
	}

	// A damaged inherited object must invalidate an incremental result. The
	// incomplete index must not block a full scan in the same writer stage.
	index, _, err := restored.openDiskIndex(ctx, DiskIndexName, restored.Manifest.VirtualBytes)
	if err != nil {
		t.Fatal(err)
	}
	var id chunkID
	if _, err := index.ReadAt(id[:], 0); err != nil {
		t.Fatal(err)
	}
	index.Close()
	name := hex.EncodeToString(id[:])
	if err := os.Remove(filepath.Join(path, chunkDirectory, name[:2], name)); err != nil {
		t.Fatal(err)
	}
	if err := restored.Verify(ctx); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("verify missing chunk returned %v", err)
	}
	if err := restored.RestoreChunkedDisk(ctx, destination); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("direct restore accepted a missing chunk: %v", err)
	}
	stage, err := repository.Begin(chunkTestFailed)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	if _, err := stage.WriteChunkedDisk(ctx, chunkTestVM, uint64(len(current)), bytes.NewReader(current), restored, nil); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("reuse missing chunk returned %v", err)
	}
	if _, err := stage.WriteChunkedDisk(ctx, chunkTestVM, uint64(len(current)), bytes.NewReader(current), nil, nil); err != nil {
		t.Fatalf("full scan could not recover missing chunk: %v", err)
	}
	if err := restored.Verify(ctx); err != nil {
		t.Fatalf("full scan did not restore the content-addressed object: %v", err)
	}
}

func publishChunkTestPoint(t *testing.T, repository *Repository, id string, disk io.ReaderAt, size uint64, base *Point, changed []DiskRange) RecoveryPoint {
	t.Helper()
	stage, err := repository.Begin(id)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	entry, err := stage.WriteChunkedDisk(t.Context(), chunkTestVM, size, disk, base, changed)
	if err != nil {
		t.Fatal(err)
	}
	point, err := stage.Seal(Manifest{
		Version: ChunkedVersion, ID: id, VMID: chunkTestVM, CreatedAt: time.Now().UTC(),
		Definition: []byte("{}"), VirtualBytes: size, Files: []File{entry},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.Publish(); err != nil {
		t.Fatal(err)
	}
	return point
}

func testChunkStorage(t *testing.T, directory string) (int, int64) {
	t.Helper()
	var count int
	var size int64
	err := filepath.WalkDir(filepath.Join(directory, chunkDirectory), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		count++
		size += info.Size()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return count, size
}

func newChunkTestRepository(t *testing.T) (*Repository, string) {
	t.Helper()
	path := t.TempDir()
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := Initialize(path); err != nil {
		t.Fatal(err)
	}
	repository, err := OpenRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(repository.Close)
	return repository, path
}

func TestChunkedDiskOffsiteRoundTrip(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the backup repository requires root-owned files")
	}
	ctx := t.Context()
	repository, _ := newChunkTestRepository(t)
	disk := make([]byte, 2*DiskChunkBytes+512)
	disk[len(disk)-1] = 'x'
	point := publishChunkTestPoint(t, repository, chunkTestFull, bytes.NewReader(disk), uint64(len(disk)), nil, nil)
	reader, err := repository.OpenPoint(point.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := writeOffsiteArchive(ctx, &archive, reader, identity.Recipient()); err != nil {
		t.Fatal(err)
	}
	if _, err := readOffsiteArchive(ctx, bytes.NewReader(archive.Bytes()), point.Manifest.ID, point.SHA256, nil, identity); err != nil {
		t.Fatalf("verify encrypted chunked backup: %v", err)
	}
	if _, err := readOffsiteArchive(ctx, bytes.NewReader(archive.Bytes()), point.Manifest.ID, strings.Repeat("0", 64), nil, identity); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("off-site verification accepted the wrong manifest digest: %v", err)
	}
	for _, entry := range []string{manifestName, "chunks/"} {
		t.Run("altered "+entry, func(t *testing.T) {
			tampered := tamperTestArchive(t, archive.Bytes(), identity, entry)
			if _, err := readOffsiteArchive(ctx, bytes.NewReader(tampered), point.Manifest.ID, point.SHA256, nil, identity); !errors.Is(err, ErrIntegrity) {
				t.Fatalf("off-site verification accepted altered %s data: %v", entry, err)
			}
		})
	}
	target, targetPath := newChunkTestRepository(t)
	archiveFile := filepath.Join(targetPath, "export.bbh.age")
	if err := os.WriteFile(archiveFile, archive.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	identityFile := filepath.Join(targetPath, "offline.age-key")
	if err := os.WriteFile(identityFile, []byte(identity.String()+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportOffsiteArchive(ctx, target, archiveFile, identityFile, point.Manifest.ID, point.SHA256); err != nil {
		t.Fatalf("import encrypted chunked backup: %v", err)
	}
	got, err := target.OpenPoint(point.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	if got.SHA256 != point.SHA256 {
		t.Fatal("encrypted transfer changed the manifest")
	}
	file, err := got.MaterializeChunkedDisk(ctx, targetPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil || !bytes.Equal(data, disk) {
		t.Fatalf("off-site disk differs from source: %v", err)
	}
	if count, _ := testChunkStorage(t, targetPath); count != 2 {
		t.Fatalf("off-site import created %d chunks, want two", count)
	}
}

func tamperTestArchive(t *testing.T, input []byte, identity *age.X25519Identity, prefix string) []byte {
	t.Helper()
	require := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	plaintext, err := age.Decrypt(bytes.NewReader(input), identity)
	require(err)
	archive := tar.NewReader(plaintext)
	var output bytes.Buffer
	encrypted, err := age.Encrypt(&output, identity.Recipient())
	require(err)
	rewritten := tar.NewWriter(encrypted)
	changed := false
	for {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		require(err)
		payload, err := io.ReadAll(archive)
		require(err)
		if !changed && len(payload) != 0 && strings.HasPrefix(header.Name, prefix) {
			payload[0] ^= 1
			changed = true
		}
		require(rewritten.WriteHeader(header))
		_, err = rewritten.Write(payload)
		require(err)
	}
	if !changed {
		t.Fatalf("archive did not contain %s", prefix)
	}
	require(rewritten.Close())
	require(encrypted.Close())
	return output.Bytes()
}

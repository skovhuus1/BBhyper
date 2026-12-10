package backup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDiskReplicaTransfer(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the replica repository requires root-owned files")
	}
	ctx := t.Context()
	require := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	source, _ := newReplicaTransferRepository(t)
	target, targetPath := newReplicaTransferRepository(t)
	const dataID = "9ee554da-c49b-44c8-8ee8-8674f7bd4c05"
	const dataSize = 1 << 30
	system := make([]byte, 3*DiskChunkBytes)
	_, err := rand.New(rand.NewSource(69)).Read(system[:DiskChunkBytes])
	require(err)
	system[DiskChunkBytes] = 21
	publish := func(id string, base *Point) RecoveryPoint {
		t.Helper()
		stage, err := source.Begin(id)
		require(err)
		defer stage.Close()
		var systemChanges, dataChanges []DiskRange
		mode, baseID := FullDiskBackup, ""
		if base != nil {
			mode, baseID = IncrementalDiskBackup, base.Manifest.ID
			systemChanges = []DiskRange{{Offset: DiskChunkBytes, Length: DiskChunkBytes + 1}}
			dataChanges = []DiskRange{{Offset: 3 * DiskChunkBytes, Length: 1}}
		}
		entry, err := stage.WriteChunkedDisk(ctx, chunkTestVM, uint64(len(system)), bytes.NewReader(system), base, systemChanges)
		require(err)
		data, stored, err := stage.WriteChunkedDataDisk(ctx, chunkTestVM, dataID, dataSize,
			chunkDataFixture{changedOnly: base != nil}, base, dataChanges)
		require(err)
		manifest := Manifest{Version: MultiDiskVersion, ID: id, VMID: chunkTestVM, CreatedAt: time.Now().UTC(),
			Definition:  []byte(`{"dataDisks":[{"id":"` + dataID + `","slot":1,"sizeGiB":1}]}`),
			LiveReplica: true, VirtualBytes: uint64(len(system)), Files: []File{entry, data},
			ChunkedDisk: &ChunkedDisk{Mode: mode, BasePointID: baseID, StoredBytes: stage.ChunkedDiskStoredBytes()},
			ChunkedDataDisks: map[string]ChunkedDataDisk{dataID: {VirtualBytes: dataSize, ChunkedDisk: ChunkedDisk{
				Mode: mode, BasePointID: baseID, StoredBytes: stored}}},
		}
		point, err := stage.Seal(manifest)
		require(err)
		require(stage.Publish())
		return point
	}
	first := publish(chunkTestFull, nil)
	base, err := source.OpenPoint(first.Manifest.ID)
	require(err)
	defer base.Close()
	system[DiskChunkBytes], system[2*DiskChunkBytes] = 0, 42
	second := publish(chunkTestDelta, base)
	full := ReplicaTransferSpec{VMID: chunkTestVM, PointID: first.Manifest.ID, ManifestSHA256: first.SHA256}
	delta := ReplicaTransferSpec{VMID: chunkTestVM, PointID: second.Manifest.ID, ManifestSHA256: second.SHA256,
		BasePointID: first.Manifest.ID, BaseManifestSHA256: first.SHA256}
	export := func(spec ReplicaTransferSpec) []byte {
		t.Helper()
		var stream bytes.Buffer
		require(source.WriteReplicaPoint(ctx, &stream, spec))
		return stream.Bytes()
	}
	receive := func(spec ReplicaTransferSpec, stream []byte) (ReplicaTransferReceipt, error) {
		t.Helper()
		return target.ReceiveReplicaPoint(ctx, bytes.NewReader(stream), spec)
	}
	fullStream, deltaStream := export(full), export(delta)
	if len(fullStream) < 4<<20 || len(deltaStream) >= 32<<10 {
		t.Fatalf("unexpected full/delta byte counts: %d / %d", len(fullStream), len(deltaStream))
	}
	if _, err := receive(delta, deltaStream); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("delta without a common base: %v", err)
	}
	firstReceipt, err := receive(full, fullStream)
	require(err)
	if firstReceipt.Reused || !firstReceipt.Live || !firstReceipt.CapturedAt.Equal(first.Manifest.CreatedAt) ||
		firstReceipt.ConfirmedAt.Before(firstReceipt.CapturedAt) || firstReceipt.BytesReceived != int64(len(fullStream)) {
		t.Fatalf("unexpected first receipt: %+v", firstReceipt)
	}
	originalChunks, _ := testChunkStorage(t, targetPath)
	wrongBase := delta
	wrongBase.BaseManifestSHA256 = strings.Repeat("a", 64)
	differentVM := delta
	differentVM.VMID = dataID
	for _, invalid := range []struct {
		name   string
		spec   ReplicaTransferSpec
		stream []byte
	}{
		{"wrong base digest", wrongBase, deltaStream},
		{"wrong VM", differentVM, deltaStream},
		{"interrupted before completion", delta, deltaStream[:len(deltaStream)-4]},
		{"unexpected suffix", delta, append(bytes.Clone(deltaStream), 1)},
	} {
		if _, err := receive(invalid.spec, invalid.stream); !errors.Is(err, ErrIntegrity) {
			t.Fatalf("%s was accepted: %v", invalid.name, err)
		}
		if point, err := target.OpenPoint(delta.PointID); !errors.Is(err, os.ErrNotExist) {
			if point != nil {
				point.Close()
			}
			t.Fatalf("%s left a visible generation: %v", invalid.name, err)
		}
	}
	if count, _ := testChunkStorage(t, targetPath); count != originalChunks {
		t.Fatalf("failed transfers left new chunks: %d instead of %d", count, originalChunks)
	}
	digest := sha256.Sum256(system[:DiskChunkBytes])
	chunk := hex.EncodeToString(digest[:])
	chunkPath := filepath.Join(targetPath, chunkDirectory, chunk[:2], chunk)
	compressed, err := os.ReadFile(chunkPath)
	require(err)
	require(os.WriteFile(chunkPath, []byte("damaged replica base chunk"), 0600))
	if _, err := receive(delta, deltaStream); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("damaged base chunk was accepted: %v", err)
	}
	require(os.WriteFile(chunkPath, compressed, 0600))
	receipt, err := receive(delta, deltaStream)
	require(err)
	if receipt.Reused || receipt.ReplicaTransferSpec != delta || !receipt.Live || receipt.BytesReceived != int64(len(deltaStream)) {
		t.Fatalf("unexpected delta receipt: %+v", receipt)
	}
	retry, err := receive(delta, deltaStream)
	require(err)
	if !retry.Reused || !retry.CapturedAt.Equal(receipt.CapturedAt) || retry.ManifestSHA256 != receipt.ManifestSHA256 {
		t.Fatalf("retry changed the generation: %+v", retry)
	}
	for _, expected := range []struct {
		point                 RecoveryPoint
		original, added, data byte
	}{{first, 21, 0, 0}, {second, 0, 42, 19}} {
		point, err := target.OpenPoint(expected.point.Manifest.ID)
		require(err)
		defer point.Close()
		require(point.Verify(ctx))
		if point.SHA256 != expected.point.SHA256 {
			t.Fatal("receiver changed the manifest")
		}
		verifyDisk := func(diskID string, want map[int64]byte) {
			t.Helper()
			entry, _, err := point.Manifest.DiskFile(diskID)
			require(err)
			disk, err := point.MaterializeDiskIndex(ctx, entry.Name, targetPath)
			require(err)
			defer disk.Close()
			for offset, expected := range want {
				var value [1]byte
				_, err := disk.ReadAt(value[:], offset)
				if err != nil || value[0] != expected {
					t.Fatalf("disk %q offset %d: got %d with %v, want %d", diskID, offset, value[0], err, expected)
				}
			}
		}
		verifyDisk("", map[int64]byte{0: system[0], DiskChunkBytes: expected.original, 2 * DiskChunkBytes: expected.added})
		verifyDisk(dataID, map[int64]byte{DiskChunkBytes: 27, 3 * DiskChunkBytes: expected.data})
	}
	ordinary, _ := newChunkTestRepository(t)
	if err := ordinary.WriteReplicaPoint(ctx, io.Discard, full); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("ordinary backup repository accepted for replica transfer: %v", err)
	}
}

func newReplicaTransferRepository(t *testing.T) (*Repository, string) {
	t.Helper()
	path := t.TempDir()
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	repository, err := openDirectory(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(repository.Close)
	repository.replica = true
	if err := initializeRepository(repository); err != nil {
		t.Fatal(err)
	}
	return repository, path
}

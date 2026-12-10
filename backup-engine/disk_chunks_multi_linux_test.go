//go:build linux

package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"testing"
	"time"

	"filippo.io/age"
)

type chunkDataFixture struct {
	changedOnly bool
}

func (d chunkDataFixture) ReadAt(buf []byte, offset int64) (int, error) {
	clear(buf)
	switch offset {
	case DiskChunkBytes:
		buf[0] = 27
	case 3 * DiskChunkBytes:
		if d.changedOnly {
			buf[0] = 19
		}
	default:
		if d.changedOnly {
			return 0, errors.New("incremental backup read an unchanged data block")
		}
	}
	if d.changedOnly && offset != 3*DiskChunkBytes {
		return 0, errors.New("incremental backup read an unchanged data block")
	}
	return len(buf), nil
}

func TestMultiDiskChunkedArchive(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the backup repository requires root-owned files")
	}
	const (
		dataID   = "9ee554da-c49b-44c8-8ee8-8674f7bd4c05"
		dataSize = 1 << 30
	)
	ctx := t.Context()
	require := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	repository, _ := newChunkTestRepository(t)
	makePoint := func(id string, reader chunkDataFixture, base *Point, changed []DiskRange) RecoveryPoint {
		t.Helper()
		stage, err := repository.Begin(id)
		require(err)
		defer stage.Close()
		system, err := stage.WriteChunkedDisk(ctx, chunkTestVM, 512, bytes.NewReader(make([]byte, 512)), nil, nil)
		require(err)
		extra, stored, err := stage.WriteChunkedDataDisk(ctx, chunkTestVM, dataID, dataSize, reader, base, changed)
		require(err)
		info := ChunkedDataDisk{VirtualBytes: dataSize, ChunkedDisk: ChunkedDisk{Mode: FullDiskBackup, StoredBytes: stored}}
		if base != nil {
			info.Mode, info.BasePointID = IncrementalDiskBackup, base.Manifest.ID
		}
		manifest := Manifest{Version: MultiDiskVersion, ID: id, VMID: chunkTestVM, CreatedAt: time.Now().UTC(),
			Definition:   json.RawMessage(`{"dataDisks":[{"id":"` + dataID + `","slot":1,"sizeGiB":1}]}`),
			VirtualBytes: 512, Files: []File{system, extra}, ChunkedDataDisks: map[string]ChunkedDataDisk{dataID: info}}
		if bad := manifest; bad.Valid() {
			bad.Files = slices.Clone(manifest.Files)
			bad.Files[1].Name = DataDiskName(dataID)
			if bad.Valid() {
				t.Fatal("manifest accepted a whole image in place of its declared index")
			}
		}
		point, err := stage.Seal(manifest)
		require(err)
		require(stage.Publish())
		return point
	}
	basePoint := makePoint(chunkTestFull, chunkDataFixture{}, nil, nil)
	base, err := repository.OpenPoint(basePoint.Manifest.ID)
	require(err)
	point := makePoint(chunkTestDelta, chunkDataFixture{changedOnly: true}, base, []DiskRange{{Offset: 3 * DiskChunkBytes, Length: 1}})
	base.Close()
	opened, err := repository.OpenPoint(point.Manifest.ID)
	require(err)
	defer opened.Close()
	require(opened.Verify(ctx))
	identity, err := age.GenerateX25519Identity()
	require(err)
	var archive bytes.Buffer
	require(writeOffsiteArchive(ctx, &archive, opened, identity.Recipient()))

	destination, path := newChunkTestRepository(t)
	stage, err := destination.Begin(point.Manifest.ID)
	require(err)
	defer stage.Close()
	_, err = readOffsiteArchive(ctx, bytes.NewReader(archive.Bytes()), point.Manifest.ID, point.SHA256, stage, identity)
	require(err)
	require(stage.Publish())
	stage.Close()
	_, err = destination.CollectUnreferencedChunks(ctx)
	require(err)
	got, err := destination.OpenPoint(point.Manifest.ID)
	require(err)
	defer got.Close()
	require(got.Verify(ctx))
	entry, capacity, err := got.Manifest.DiskFile(dataID)
	require(err)
	if capacity != dataSize || entry.Name != dataDiskIndexName(dataID) || got.SHA256 != point.SHA256 {
		t.Fatalf("unexpected disk in offsite point: %+v", entry)
	}
	disk, err := got.MaterializeDiskIndex(ctx, entry.Name, path)
	require(err)
	defer disk.Close()
	for offset, expected := range map[int64]byte{0: 0, DiskChunkBytes: 27, 3 * DiskChunkBytes: 19} {
		var actual [1]byte
		_, err := disk.ReadAt(actual[:], offset)
		require(err)
		if actual[0] != expected {
			t.Fatalf("offset %d in restored disk had %d instead of %d", offset, actual[0], expected)
		}
	}
	if _, err := disk.ReadAt(make([]byte, 1), dataSize); !errors.Is(err, io.EOF) {
		t.Fatalf("wrong restored data disk capacity: %v", err)
	}
}

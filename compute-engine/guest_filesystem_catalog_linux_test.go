//go:build linux

package compute

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestReadQCOW2SnapshotTable(t *testing.T) {
	const capacity = 1 << 30
	const table = 512
	const target = "bbh-cdbf37cb-7e56-4d24-9770-c2d594d3d300"
	order := binary.BigEndian
	image := make([]byte, 1024)
	order.PutUint32(image[:4], 0x514649fb)
	order.PutUint32(image[4:8], 3)
	order.PutUint32(image[20:24], 9)
	order.PutUint64(image[24:32], capacity)
	order.PutUint32(image[60:64], 2)
	order.PutUint64(image[64:72], table)
	offset, end := table, table
	for _, name := range []string{"previous-manual-snapshot", target} {
		const extra = 24
		order.PutUint16(image[offset+12:], 1)
		order.PutUint16(image[offset+14:], uint16(len(name)))
		order.PutUint32(image[offset+36:], extra)
		copy(image[offset+40+extra:], "1"+name)
		end = offset + 40 + extra + 1 + len(name)
		offset = (end + 7) &^ 7
	}
	for _, data := range [][]byte{image, image[:end]} {
		snapshots, err := readQCOW2SnapshotTable(t.Context(), bytes.NewReader(data), int64(len(data)), capacity)
		if err != nil || len(snapshots) != 1 || snapshots[0] != (blockSnapshot{ID: "1", Name: target}) {
			t.Fatalf("read snapshots from image of %d bytes: %+v, %v", len(data), snapshots, err)
		}
	}
	for _, version := range []uint32{2, 3} {
		data := bytes.Clone(image)
		order.PutUint32(data[4:8], version)
		count, gotVersion, offset, err := readQCOW2SnapshotIndex(bytes.NewReader(data), int64(end), 0)
		if err != nil || count != 2 || gotVersion != version || offset != table {
			t.Fatalf("snapshot index for version %d: count %d, version %d, offset %d: %v", version, count, gotVersion, offset, err)
		}
	}
	for _, test := range []struct {
		name   string
		mutate func([]byte) []byte
	}{
		{"truncated entry", func(data []byte) []byte { return data[:end-1] }},
		{"external data", func(data []byte) []byte { data[79] = 4; return data }},
		{"oversized table count", func(data []byte) []byte { order.PutUint32(data[60:64], 1<<31); return data }},
		{"misaligned table", func(data []byte) []byte { order.PutUint64(data[64:72], table+1); return data }},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := test.mutate(bytes.Clone(image))
			if _, err := readQCOW2SnapshotTable(t.Context(), bytes.NewReader(data), int64(len(data)), capacity); err == nil {
				t.Fatal("accepted invalid snapshot table")
			}
		})
	}
}

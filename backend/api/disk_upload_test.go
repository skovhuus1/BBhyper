package api

import (
	"bytes"
	"context"
	"testing"
	"virtualization-platform/compute-engine"
)

func TestTransferDiskBoundaries(t *testing.T) {
	for _, c := range []struct {
		n    int
		size int64
		ok   bool
	}{{0, -1, false}, {5, 6, false}, {compute.DiskUploadChunk + 7, -1, true}, {compute.DiskUploadChunk, compute.DiskUploadChunk, true}} {
		offset := int64(0)
		finished := false
		err := transferDisk(context.Background(), bytes.NewReader(make([]byte, c.n)), c.size, func(_ context.Context, pos int64, data []byte, action string) error {
			if pos != offset || len(data) > compute.DiskUploadChunk || finished {
				t.Fatal("order")
			}
			offset += int64(len(data))
			finished = action == "finish"
			return nil
		}, func(pos int64) error {
			if pos != offset {
				t.Fatal("progress")
			}
			return nil
		})
		if (err == nil) != c.ok || finished != c.ok || offset != int64(c.n) {
			t.Fatal(c, err)
		}
	}
}

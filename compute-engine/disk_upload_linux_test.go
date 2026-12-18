package compute

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiskChunkPublication(t *testing.T) {
	dir := t.TempDir()
	key := strings.Repeat("a", 64)
	name := DiskUploadName(key, "qcow2")
	if name == "" || DiskUploadName(key, "../raw") != "" || DiskUploadName("../", "raw") != "" {
		t.Fatal("unsafe name")
	}
	write := func(n int64, data, action string) error {
		return writeDiskChunk(context.Background(), dir, key, "qcow2", n, []byte(data), action)
	}
	for i := 0; i < 2; i++ {
		if err := write(0, "abc", "append"); err != nil {
			t.Fatal(err)
		}
	}
	if write(0, "xyz", "append") == nil || write(2, "", "finish") == nil {
		t.Fatal("accepted different data or size")
	}
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("partial visible")
	}
	if err := write(0, "", "cancel"); err != nil {
		t.Fatal(err)
	}
	if write(3, "", "finish") == nil {
		t.Fatal("cancelled file published")
	}
	if err := write(0, "abc", "append"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := write(3, "", "finish"); err != nil {
			t.Fatal(err)
		}
	}
	if write(0, "def", "append") == nil {
		t.Fatal("overwrote published file")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "abc" {
		t.Fatal(err)
	}
}

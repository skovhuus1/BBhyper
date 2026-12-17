package compute

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRestoreTargetBinding(t *testing.T) {
	req := FilesystemSnapshotRestoreRequest{SourceVMID: NewID(), GenerationID: NewID(), SourceRevision: strings.Repeat("a", 64), VMID: NewID(), Name: "original"}
	if !req.Valid() || req.OperationID() != req.VMID {
		t.Fatal("ordinary restore rejected")
	}
	req.ReplaceOperationID = NewID()
	if req.Valid() {
		t.Fatal("replacement of a third machine accepted")
	}
	req.VMID = req.SourceVMID
	if !req.Valid() || req.OperationID() != req.ReplaceOperationID {
		t.Fatal("explicit replacement rejected")
	}
	receipt := FilesystemSnapshotRestoreStatus{State: "completed", Receipt: &FilesystemSnapshotRestoreReceipt{FilesystemSnapshotRestoreRequest: req, VirtualBytes: 1 << 30}}
	req.ReplaceOperationID = NewID()
	if receipt.Valid(req) {
		t.Fatal("receipt replayed across replacement operations")
	}
	req.ReplaceOperationID = ""
	if req.Valid() {
		t.Fatal("implicit replacement accepted")
	}
}

func TestStagedSnapshotCopy(t *testing.T) {
	dir := t.TempDir()
	data := append(make([]byte, 2<<20), []byte("last extent")...)
	src, err := os.Create(filepath.Join(dir, "source"))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if _, err := src.Write(data); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "stage")
	dst, err := os.Create(target)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	report := func(p SnapshotRestoreProgress) {
		if !p.Valid() {
			t.Fatal(p)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := copySnapshotImage(ctx, src, dst, int64(len(data)), report); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := copySnapshotImage(context.Background(), src, dst, int64(len(data)), report); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("bad staged copy", err)
	}
	if _, err := dst.WriteAt([]byte("X"), 0); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(src.Name())
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("source changed", err)
	}
}

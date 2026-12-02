package media

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	compute "virtualization-platform/compute-engine"
)

func TestISOUploadResumesAndPublishesPermanentMedia(t *testing.T) {
	root, id := t.TempDir(), compute.NewID()
	owner := UploadOwner{Organization: compute.NewID(), User: compute.NewID()}
	other := UploadOwner{Organization: owner.Organization, User: compute.NewID()}
	image := make([]byte, UploadChunkBytes+17*2048)
	copy(image[16*2048+1:], "CD001")
	image[len(image)-1] = 'Z'
	digest := fmt.Sprintf("%x", sha256.Sum256(image))
	request := UploadRequest{Action: "begin", Name: "Installer.iso", Size: int64(len(image)), SHA256: digest}
	disk := NewDownloader(root)
	ctx := t.Context()
	begin, err := disk.ManageUpload(ctx, id, owner, request)
	if err != nil || begin.Offset != 0 || !begin.Valid() {
		t.Fatalf("ready status: %+v %v", begin, err)
	}
	if _, err := disk.ManageUpload(ctx, id, other, request); !errors.Is(err, Error{Code: "iso_upload_missing"}) {
		t.Fatalf("another operator opened an upload: %v", err)
	}
	if _, err := disk.AppendUpload(ctx, id, other, 0, image[:UploadChunkBytes]); !errors.Is(err, Error{Code: "iso_upload_missing"}) {
		t.Fatalf("another operator appended data: %v", err)
	}
	if _, err := disk.AppendUpload(ctx, id, owner, UploadChunkBytes, image[UploadChunkBytes:]); !errors.Is(err, Error{Code: "iso_upload_offset"}) {
		t.Fatalf("accepted a gap in an upload: %v", err)
	}
	first, err := disk.AppendUpload(ctx, id, owner, 0, image[:UploadChunkBytes])
	if err != nil || first.Offset != UploadChunkBytes {
		t.Fatalf("first checkpoint: %+v %v", first, err)
	}
	if _, err := os.Stat(filepath.Join(root, request.Name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("published an incomplete image: %v", err)
	}
	// An interrupted write left bytes beyond the last synced receipt.
	partial := filepath.Join(root, uploadPath(id, ".part"))
	if err := os.Truncate(partial, int64(len(image))+100); err != nil {
		t.Fatal(err)
	}
	disk = NewDownloader(root)
	checkpoint, err := disk.ManageUpload(ctx, id, owner, request)
	if err != nil || checkpoint.Offset != first.Offset {
		t.Fatalf("reopened checkpoint: %+v %v", checkpoint, err)
	}
	duplicate, err := disk.AppendUpload(ctx, id, owner, 0, image[:UploadChunkBytes])
	if err != nil || duplicate.Offset != first.Offset {
		t.Fatalf("replayed identical chunk: %+v %v", duplicate, err)
	}
	changed := bytes.Clone(image[:UploadChunkBytes])
	changed[0] = 42
	if _, err := disk.AppendUpload(ctx, id, owner, 0, changed); !errors.Is(err, Error{Code: "iso_conflict"}) {
		t.Fatalf("altered replay was accepted: %v", err)
	}
	last, err := disk.AppendUpload(ctx, id, owner, checkpoint.Offset, image[UploadChunkBytes:])
	if err != nil || last.Offset != int64(len(image)) {
		t.Fatalf("last checkpoint: %+v %v", last, err)
	}
	// Recover when publication succeeded before the result receipt was committed.
	if err := os.Link(partial, filepath.Join(root, request.Name)); err != nil {
		t.Fatal(err)
	}
	finish := UploadRequest{Action: "finish"}
	for range 2 {
		result, err := NewDownloader(root).ManageUpload(ctx, id, owner, finish)
		if err != nil || !result.Valid() || result.Result == nil || result.Result.Policy != Permanent ||
			!result.Result.Verified || result.Result.SHA256 != digest || result.Result.CacheID != "" {
			t.Fatalf("finalized upload: %+v %v", result, err)
		}
	}
	if _, err := disk.ManageUpload(ctx, id, owner, UploadRequest{Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, request.Name))
	if err != nil || !bytes.Equal(data, image) {
		t.Fatalf("permanent source changed: %d bytes %v", len(data), err)
	}
	if _, err := os.Stat(partial); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("published upload retained the staging link: %v", err)
	}
}

func TestISOUploadRejectsInvalidMediaAndPreservesAnExistingISO(t *testing.T) {
	for _, scenario := range []struct{ name, code string }{
		{"wrong-checksum", "iso_checksum"}, {"invalid-format", "iso_format"}, {"name-taken", "iso_conflict"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root, id := t.TempDir(), compute.NewID()
			owner := UploadOwner{Organization: compute.NewID(), User: compute.NewID()}
			disk := NewDownloader(root)
			image := make([]byte, 17*2048)
			if scenario.name != "invalid-format" {
				copy(image[16*2048+1:], "CD001")
			}
			request := UploadRequest{Action: "begin", Name: "Installer.iso", Size: int64(len(image))}
			if scenario.name == "wrong-checksum" {
				request.SHA256 = fmt.Sprintf("%064d", 0)
			}
			if _, err := disk.ManageUpload(t.Context(), id, owner, request); err != nil {
				t.Fatal(err)
			}
			if _, err := disk.AppendUpload(t.Context(), id, owner, 0, image); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, request.Name)
			if scenario.name == "name-taken" {
				if err := os.WriteFile(path, []byte("prior media"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := disk.ManageUpload(t.Context(), id, owner, UploadRequest{Action: "finish"}); !errors.Is(err, Error{Code: scenario.code}) {
				t.Fatalf("wanted %s, got %v", scenario.code, err)
			}
			if _, err := disk.ManageUpload(t.Context(), id, owner, UploadRequest{Action: "cancel"}); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if scenario.name == "name-taken" && string(data) != "prior media" || scenario.name != "name-taken" && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("invalid upload altered the destination: %d bytes %v", len(data), err)
			}
		})
	}
}

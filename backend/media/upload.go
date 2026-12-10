package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"virtualization-platform/compute-engine"
)

const (
	UploadChunkBytes    = 4 << 20
	UploadStorageHeader = "Upload-Storage"
	MaxUploadBytes      = 64 << 30
	UploadTimeout       = 10 * time.Minute
	uploadDirectory     = ".uploads"
	uploadLifetime      = 24 * time.Hour
	maxActiveUploads    = 8
)

type UploadOwner struct {
	Organization string `json:"organization"`
	User         string `json:"user"`
}

func (o UploadOwner) Valid() bool { return compute.ValidID(o.Organization) && compute.ValidID(o.User) }

type UploadRequest struct {
	Action    string `json:"action"`
	Name      string `json:"name,omitempty"`
	Size      int64  `json:"size,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	StorageID string `json:"storageId,omitempty"`
}

func (r UploadRequest) Valid() bool {
	if r.StorageID != "" && !compute.ValidID(r.StorageID) {
		return false
	}
	switch r.Action {
	case "begin":
		return compute.ValidMediaName(r.Name) && r.Size >= 17*2048 && r.Size <= MaxUploadBytes &&
			r.Size%2048 == 0 && (r.SHA256 == "" || ValidChecksum(r.SHA256))
	case "finish", "cancel":
		return r.Name == "" && r.Size == 0 && r.SHA256 == ""
	default:
		return false
	}
}

type UploadStatus struct {
	Size   int64   `json:"size"`
	Offset int64   `json:"offset"`
	Result *Result `json:"result,omitempty"`
}

func (s UploadStatus) Valid() bool {
	if s.Size < 17*2048 || s.Size > MaxUploadBytes || s.Size%2048 != 0 || s.Offset < 0 || s.Offset > s.Size ||
		(s.Offset != s.Size && s.Offset%UploadChunkBytes != 0) {
		return false
	}
	return s.Result == nil || (s.Offset == s.Size && s.Result.Bytes == s.Size && compute.ValidMediaName(s.Result.Name) &&
		(s.Result.StorageID == "" || compute.ValidID(s.Result.StorageID)) &&
		ValidChecksum(s.Result.SHA256) && s.Result.Policy == Permanent && s.Result.CacheID == "")
}

type uploadRecord struct {
	Owner   UploadOwner   `json:"owner"`
	Request UploadRequest `json:"request"`
	Status  UploadStatus  `json:"status"`
	Updated time.Time     `json:"updated"`
}

func (d *Downloader) ManageUpload(ctx context.Context, id string, owner UploadOwner, request UploadRequest) (UploadStatus, error) {
	if !compute.ValidID(id) || !owner.Valid() || !request.Valid() {
		return UploadStatus{}, Error{Code: "invalid_iso_upload"}
	}
	if !d.upload.TryLock() {
		return UploadStatus{}, Error{Code: "host_busy"}
	}
	defer d.upload.Unlock()
	target, closeTarget, err := d.openTarget(ctx, request.StorageID, request.Action == "begin")
	if err != nil {
		return UploadStatus{}, err
	}
	defer closeTarget()
	root, err := target.openUploadRoot()
	if err != nil {
		return UploadStatus{}, err
	}
	defer root.Close()
	record, err := ownedUpload(root, id, owner)
	if request.Action == "begin" && errors.Is(err, Error{Code: "iso_upload_missing"}) {
		return target.beginUpload(root, id, owner, request)
	}
	if err != nil {
		return UploadStatus{}, err
	}
	if request.StorageID != record.Request.StorageID || request.Action == "begin" && request != record.Request {
		return UploadStatus{}, Error{Code: "iso_conflict"}
	}
	if record.Status.Result != nil || request.Action == "begin" {
		return record.Status, nil
	}
	if request.Action == "cancel" {
		if err := removeUpload(root, id); err != nil {
			return UploadStatus{}, err
		}
		return UploadStatus{Size: record.Request.Size}, nil
	}
	return finishUpload(ctx, root, id, record)
}

func (d *Downloader) AppendUpload(ctx context.Context, id string, owner UploadOwner, offset int64, chunk []byte) (UploadStatus, error) {
	return d.AppendUploadAt(ctx, id, owner, "", offset, chunk)
}

func (d *Downloader) AppendUploadAt(ctx context.Context, id string, owner UploadOwner, storageID string, offset int64, chunk []byte) (UploadStatus, error) {
	if !compute.ValidID(id) || !owner.Valid() || offset < 0 || offset%UploadChunkBytes != 0 || len(chunk) == 0 ||
		len(chunk) > UploadChunkBytes || storageID != "" && !compute.ValidID(storageID) {
		return UploadStatus{}, Error{Code: "invalid_iso_upload"}
	}
	if !d.upload.TryLock() {
		return UploadStatus{}, Error{Code: "host_busy"}
	}
	defer d.upload.Unlock()
	target, closeTarget, err := d.openTarget(ctx, storageID, false)
	if err != nil {
		return UploadStatus{}, err
	}
	defer closeTarget()
	root, err := target.openUploadRoot()
	if err != nil {
		return UploadStatus{}, err
	}
	defer root.Close()
	record, err := ownedUpload(root, id, owner)
	if err != nil {
		return UploadStatus{}, err
	}
	if record.Request.StorageID != storageID {
		return UploadStatus{}, Error{Code: "iso_conflict"}
	}
	state := record.Status
	if offset >= state.Size || offset > state.Offset || int64(len(chunk)) != min(UploadChunkBytes, state.Size-offset) {
		return UploadStatus{}, Error{Code: "iso_upload_offset"}
	}
	if err := ctx.Err(); err != nil {
		return UploadStatus{}, err
	}
	if offset < state.Offset {
		path := uploadPath(id, ".part")
		if state.Result != nil {
			path = record.Request.Name
		}
		if !uploadChunkMatches(root, path, offset, chunk) {
			return UploadStatus{}, Error{Code: "iso_conflict"}
		}
		return state, nil
	}
	space, err := target.availableSpace()
	if err != nil {
		return UploadStatus{}, err
	}
	if uint64(len(chunk)) > space {
		return UploadStatus{}, Error{Code: "iso_disk_space"}
	}
	file, err := root.OpenFile(uploadPath(id, ".part"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return UploadStatus{}, Error{Code: "iso_storage_unavailable"}
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() < state.Offset {
		return UploadStatus{}, Error{Code: "iso_storage_unavailable"}
	}
	// Drop bytes written after the last committed checkpoint before retrying.
	if file.Truncate(offset) != nil {
		return UploadStatus{}, Error{Code: "iso_storage_unavailable"}
	}
	if n, err := file.WriteAt(chunk, offset); err != nil || n != len(chunk) || file.Sync() != nil {
		return UploadStatus{}, Error{Code: "iso_storage_unavailable"}
	}
	record.Status.Offset += int64(len(chunk))
	return saveUpload(root, id, record)
}

func (d *Downloader) openUploadRoot() (*os.Root, error) {
	root, err := os.OpenRoot(d.directory)
	if err != nil {
		return nil, Error{Code: "iso_storage_unavailable"}
	}
	created := root.Mkdir(uploadDirectory, 0700)
	if created != nil && !errors.Is(created, os.ErrExist) {
		root.Close()
		return nil, Error{Code: "iso_storage_unavailable"}
	}
	info, err := root.Lstat(uploadDirectory)
	if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		root.Close()
		return nil, Error{Code: "iso_storage_unavailable"}
	}
	if created == nil {
		if err := syncMediaDirectory(root, "."); err != nil {
			root.Close()
			return nil, err
		}
	}
	return root, nil
}

func uploadPath(id, suffix string) string { return filepath.Join(uploadDirectory, id+suffix) }

func readUpload(root *os.Root, id string) (uploadRecord, error) {
	var record uploadRecord
	file, err := root.Open(uploadPath(id, ".json"))
	if errors.Is(err, os.ErrNotExist) {
		return record, Error{Code: "iso_upload_missing"}
	}
	if err != nil {
		return record, Error{Code: "iso_storage_unavailable"}
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, 8192))
	if decoder.Decode(&record) != nil || decoder.Decode(new(any)) != io.EOF || !record.Owner.Valid() ||
		record.Request.Action != "begin" || !record.Request.Valid() || record.Request.Size != record.Status.Size ||
		!record.Status.Valid() || record.Updated.IsZero() ||
		(record.Status.Result != nil && record.Status.Result.StorageID != record.Request.StorageID) {
		return uploadRecord{}, Error{Code: "iso_storage_unavailable"}
	}
	return record, nil
}

func ownedUpload(root *os.Root, id string, owner UploadOwner) (uploadRecord, error) {
	record, err := readUpload(root, id)
	if err != nil {
		return uploadRecord{}, err
	}
	if record.Owner != owner || time.Since(record.Updated) >= uploadLifetime {
		return uploadRecord{}, Error{Code: "iso_upload_missing"}
	}
	return record, nil
}

func (d *Downloader) beginUpload(root *os.Root, id string, owner UploadOwner, request UploadRequest) (UploadStatus, error) {
	if _, err := root.Lstat(request.Name); !errors.Is(err, os.ErrNotExist) {
		return UploadStatus{}, Error{Code: "iso_conflict"}
	}
	folder, err := root.Open(uploadDirectory)
	if err != nil {
		return UploadStatus{}, Error{Code: "iso_storage_unavailable"}
	}
	defer folder.Close()
	entries, err := folder.Readdirnames(-1)
	if err != nil {
		return UploadStatus{}, Error{Code: "iso_storage_unavailable"}
	}
	active, required := 0, uint64(request.Size)
	for _, entry := range entries {
		other, found := strings.CutSuffix(entry, ".json")
		if !found || !compute.ValidID(other) {
			continue
		}
		record, err := readUpload(root, other)
		if err != nil {
			return UploadStatus{}, err
		}
		if time.Since(record.Updated) >= uploadLifetime {
			if err := removeUpload(root, other); err != nil {
				return UploadStatus{}, err
			}
			continue
		}
		if other == id {
			return UploadStatus{}, Error{Code: "iso_upload_missing"}
		}
		if record.Status.Result == nil {
			if record.Request.Name == request.Name {
				return UploadStatus{}, Error{Code: "iso_conflict"}
			}
			active++
			required += uint64(record.Status.Size - record.Status.Offset)
		}
	}
	if active >= maxActiveUploads {
		return UploadStatus{}, Error{Code: "iso_upload_limit"}
	}
	available, err := d.availableSpace()
	if err != nil {
		return UploadStatus{}, err
	}
	if required > available {
		return UploadStatus{}, Error{Code: "iso_disk_space"}
	}
	return saveUpload(root, id, uploadRecord{Owner: owner, Request: request, Status: UploadStatus{Size: request.Size}})
}

func finishUpload(ctx context.Context, root *os.Root, id string, record uploadRecord) (UploadStatus, error) {
	if record.Status.Offset != record.Status.Size {
		return UploadStatus{}, Error{Code: "iso_upload_offset"}
	}
	path := uploadPath(id, ".part")
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != record.Status.Size {
		return UploadStatus{}, Error{Code: "iso_storage_unavailable"}
	}
	result, err := inspect(ctx, root, path, record.Request.SHA256)
	if err != nil {
		return UploadStatus{}, err
	}
	if err := ctx.Err(); err != nil {
		return UploadStatus{}, err
	}
	if root.Chmod(path, 0644) != nil {
		return UploadStatus{}, Error{Code: "iso_storage_unavailable"}
	}
	if err := root.Link(path, record.Request.Name); errors.Is(err, os.ErrExist) {
		published, err := root.Lstat(record.Request.Name)
		if err != nil || !os.SameFile(info, published) {
			return UploadStatus{}, Error{Code: "iso_conflict"}
		}
	} else if err != nil {
		return UploadStatus{}, Error{Code: "iso_storage_unavailable"}
	}
	if err := syncMediaDirectory(root, "."); err != nil {
		return UploadStatus{}, err
	}
	result.Name, result.Policy, result.Verified = record.Request.Name, Permanent, record.Request.SHA256 != ""
	result.StorageID = record.Request.StorageID
	record.Status.Result = &result
	status, err := saveUpload(root, id, record)
	if err != nil {
		return UploadStatus{}, err
	}
	_ = root.Remove(path)
	return status, nil
}

func uploadChunkMatches(root *os.Root, name string, offset int64, chunk []byte) bool {
	file, err := root.Open(name)
	if err != nil {
		return false
	}
	defer file.Close()
	buffer := make([]byte, len(chunk))
	_, err = file.ReadAt(buffer, offset)
	return err == nil && bytes.Equal(buffer, chunk)
}

func saveUpload(root *os.Root, id string, record uploadRecord) (UploadStatus, error) {
	record.Updated = time.Now().UTC()
	if err := saveMediaRecord(root, uploadDirectory, uploadPath(id, ".json"), record); err != nil {
		return UploadStatus{}, err
	}
	return record.Status, syncMediaDirectory(root, uploadDirectory)
}

func removeUpload(root *os.Root, id string) error {
	for _, suffix := range []string{".part", ".json"} {
		if err := root.Remove(uploadPath(id, suffix)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Error{Code: "iso_storage_unavailable"}
		}
	}
	return syncMediaDirectory(root, uploadDirectory)
}

func syncMediaDirectory(root *os.Root, path string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	directory, err := root.Open(path)
	if err != nil {
		return Error{Code: "iso_storage_unavailable"}
	}
	defer directory.Close()
	if directory.Sync() != nil {
		return Error{Code: "iso_storage_unavailable"}
	}
	return nil
}

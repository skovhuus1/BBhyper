package media

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

type Progress struct {
	Bytes          int64 `json:"bytes"`
	Total          int64 `json:"total,omitempty"`
	BytesPerSecond int64 `json:"bytesPerSecond,omitempty"`
}

type Result struct {
	Name      string `json:"name"`
	Bytes     int64  `json:"bytes"`
	SHA256    string `json:"sha256"`
	SHA512    string `json:"sha512,omitempty"`
	Signer    string `json:"signer,omitempty"`
	Verified  bool   `json:"verified"`
	Reused    bool   `json:"reused"`
	Policy    string `json:"policy,omitempty"`
	CacheID   string `json:"cacheId,omitempty"`
	StorageID string `json:"storageId,omitempty"`
}

// MatchesChecksums verifies the agent's receipt for the requested image bytes.
func (r Result) MatchesChecksums(expected256, expected512 string) bool {
	return ValidChecksum(r.SHA256) &&
		(expected256 == "" || r.Verified && r.SHA256 == expected256) &&
		(expected512 == "" || r.Verified && r.SHA512 == expected512)
}

func (r Result) MatchesPublisher(signature *PublisherSignature) bool {
	return signature == nil || r.Verified && r.Signer == signature.Fingerprint
}

const (
	Permanent = "PERMANENT"
	Temporary = "TEMPORARY"
)

type Event struct {
	Progress *Progress `json:"progress,omitempty"`
	Result   *Result   `json:"result,omitempty"`
	Error    *Error    `json:"error,omitempty"`
}

type Downloader struct {
	directory       string
	client          *http.Client
	approvedClient  *http.Client
	approvedOrigins map[string]bool
	download        sync.Mutex
	upload          sync.Mutex
}

func NewDownloader(directory string) *Downloader {
	return &Downloader{directory: directory, client: sourceClient(false)}
}

func NewDownloaderWithApprovedOrigins(directory, configured string) (*Downloader, error) {
	d := NewDownloader(directory)
	d.approvedOrigins = make(map[string]bool)
	for _, entry := range strings.Fields(configured) {
		source, err := endpoint(entry)
		if err != nil || (source.Path != "" && source.Path != "/") || source.RawQuery != "" || source.ForceQuery {
			return nil, errors.New("invalid BBHYPER_ISO_HTTPS_ORIGINS entry")
		}
		if address, err := netip.ParseAddr(source.Hostname()); err == nil && !privateSourceIP(address) {
			return nil, errors.New("disallowed address in BBHYPER_ISO_HTTPS_ORIGINS")
		}
		d.approvedOrigins[httpsOrigin(source)] = true
	}
	d.approvedClient = sourceClient(true)
	return d, nil
}

func (d *Downloader) clientFor(input Request) (*http.Client, error) {
	source, err := url.Parse(input.URL)
	if err != nil {
		return nil, Error{Code: "invalid_iso_source"}
	}
	if !input.Temporary && d.approvedOrigins[httpsOrigin(source)] {
		return d.approvedClient, nil
	}
	if input.Auth != nil {
		return nil, Error{Code: "iso_source_unapproved"}
	}
	if address, err := netip.ParseAddr(source.Hostname()); err == nil && !PublicIP(address) {
		return nil, Error{Code: "iso_source_blocked"}
	}
	return d.client, nil
}

type receipt struct {
	Request string `json:"request"`
	ETag    string `json:"etag,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
}

const incomingDirectory = ".downloads"

func (d *Downloader) Download(ctx context.Context, id string, input Request, report func(Progress) error) (result Result, err error) {
	request, err := input.Normalize()
	if err != nil {
		return Result{}, err
	}
	if !compute.ValidID(id) {
		return Result{}, Error{Code: "invalid_iso"}
	}
	client, err := d.clientFor(request)
	if err != nil {
		return Result{}, err
	}
	if !d.download.TryLock() {
		return Result{}, Error{Code: "host_busy"}
	}
	defer d.download.Unlock()
	target, closeTarget, err := d.openTarget(ctx, request.StorageID, true)
	if err != nil {
		return Result{}, err
	}
	defer closeTarget()
	defer func() {
		if err == nil {
			result.StorageID = request.StorageID
		}
	}()
	if request.Temporary {
		return target.downloadTemporary(ctx, id, request, client, report)
	}
	if result, promoted := target.promoteCached(ctx, request); promoted {
		return result, nil
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	result, err = target.downloadInto(ctx, id, request, client, report)
	if err == nil {
		result.Policy = Permanent
	}
	return result, err
}

func openedDirectoryPath(directory *os.File) string {
	return fmt.Sprintf("/proc/self/fd/%d", directory.Fd())
}

// Keep the bind mount open while reusing the normal writer for this target.
// The caller acquires the download or upload mutex on the original downloader.
func (d *Downloader) openTarget(ctx context.Context, id string, create bool) (*Downloader, func(), error) {
	if id == "" {
		return d, func() {}, nil
	}
	if create {
		if err := storage.EnsureLocalISOStore(ctx, id); err != nil {
			return nil, nil, Error{Code: "iso_storage_unavailable"}
		}
	}
	directory, closeTarget, err := storage.OpenLocalISOStoreForWrite(id)
	if err != nil {
		return nil, nil, Error{Code: "iso_storage_unavailable"}
	}
	return &Downloader{directory: openedDirectoryPath(directory)}, closeTarget, nil
}

// Promote only a verified cache file. Its existing cache path remains usable by active guests.
func (d *Downloader) promoteCached(ctx context.Context, request Request) (Result, bool) {
	if request.SHA256 == "" {
		return Result{}, false
	}
	root, err := os.OpenRoot(d.directory)
	if err != nil {
		return Result{}, false
	}
	defer root.Close()
	if _, err := root.Lstat(request.Name); !errors.Is(err, os.ErrNotExist) {
		return Result{}, false
	}
	cache, err := root.Lstat(compute.MediaCacheName)
	if err != nil || !cache.IsDir() {
		return Result{}, false
	}
	path := filepath.Join(compute.MediaCacheName, request.SHA256+".iso")
	result, err := inspectDownload(ctx, root, path, request.SHA256, request.SHA512, request.Signature)
	if err != nil || ctx.Err() != nil || root.Link(path, request.Name) != nil {
		return Result{}, false
	}
	result.Name, result.Verified, result.Reused, result.Policy = request.Name, true, true, Permanent
	return result, true
}

func (d *Downloader) PullPeerISO(ctx context.Context, id, name, digest, source string, client *http.Client, report func(Progress) error) (Result, error) {
	return d.PullPeerISOTo(ctx, id, name, digest, source, "", client, report)
}

func (d *Downloader) PullPeerISOTo(ctx context.Context, id, name, digest, source, storageID string, client *http.Client, report func(Progress) error) (Result, error) {
	if !compute.ValidID(id) || !compute.ValidMediaName(name) || !ValidChecksum(digest) || client == nil ||
		storageID != "" && !compute.ValidID(storageID) {
		return Result{}, Error{Code: "invalid_iso"}
	}
	if !d.download.TryLock() {
		return Result{}, Error{Code: "host_busy"}
	}
	defer d.download.Unlock()
	target, closeTarget, err := d.openTarget(ctx, storageID, true)
	if err != nil {
		return Result{}, err
	}
	defer closeTarget()
	result, err := target.downloadTemporary(ctx, id, Request{URL: source, Name: name, SHA256: digest, StorageID: storageID, Temporary: true, requireOwner: true}, client, report)
	if err == nil {
		result.StorageID = storageID
	}
	return result, err
}

func (d *Downloader) downloadTemporary(ctx context.Context, id string, request Request, client *http.Client, report func(Progress) error) (Result, error) {
	root, err := os.OpenRoot(d.directory)
	if err != nil {
		return Result{}, Error{Code: "iso_storage_unavailable"}
	}
	defer root.Close()
	if result, err := inspectDownload(ctx, root, request.Name, request.SHA256, request.SHA512, request.Signature); err == nil {
		result.Verified, result.Reused, result.Policy = true, true, Permanent
		return result, nil
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err := root.Mkdir(compute.MediaCacheName, 0755); err == nil {
		if err := root.Chmod(compute.MediaCacheName, 0755); err != nil {
			return Result{}, Error{Code: "iso_storage_unavailable"}
		}
	} else if !errors.Is(err, os.ErrExist) {
		return Result{}, Error{Code: "iso_storage_unavailable"}
	}
	info, err := root.Lstat(compute.MediaCacheName)
	if err != nil || !info.IsDir() {
		return Result{}, Error{Code: "iso_storage_unavailable"}
	}
	cache := Downloader{directory: filepath.Join(d.directory, compute.MediaCacheName)}
	content := request
	content.Name = request.SHA256 + ".iso"
	result, err := cache.downloadInto(ctx, id, content, client, report)
	if err == nil {
		result.Name, result.Policy = request.Name, Temporary
	}
	return result, err
}

func (d *Downloader) downloadInto(ctx context.Context, id string, request Request, client *http.Client, report func(Progress) error) (Result, error) {
	root, err := os.OpenRoot(d.directory)
	if err != nil {
		return Result{}, Error{Code: "iso_storage_unavailable"}
	}
	defer root.Close()
	if err := root.Mkdir(incomingDirectory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return Result{}, Error{Code: "iso_storage_unavailable"}
	}
	info, err := root.Lstat(incomingDirectory)
	if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return Result{}, Error{Code: "iso_storage_unavailable"}
	}
	receiptRequest := request
	receiptRequest.Auth = nil
	encoded, err := json.Marshal(receiptRequest)
	if err != nil {
		return Result{}, err
	}
	operation := fmt.Sprintf("%x", sha256.Sum256(encoded))
	recordPath := filepath.Join(incomingDirectory, id+".json")
	temporary := filepath.Join(incomingDirectory, id+".part")
	state, err := loadReceipt(root, recordPath)
	if err != nil {
		return Result{}, err
	}
	if state.Request != "" && state.Request != operation {
		return Result{}, Error{Code: "iso_conflict"}
	}
	state.Request = operation
	if _, err := root.Lstat(request.Name); err == nil {
		expected := request.SHA256
		if expected == "" {
			expected = state.SHA256
		}
		if !ValidChecksum(expected) {
			return Result{}, Error{Code: "iso_conflict"}
		}
		result, err := inspectDownload(ctx, root, request.Name, expected, request.SHA512, request.Signature)
		if err != nil {
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			if errors.Is(err, Error{Code: "iso_signature_unavailable"}) {
				return Result{}, err
			}
			return Result{}, Error{Code: "iso_conflict"}
		}
		result.Verified, result.Reused = request.SHA256 != "", true
		_ = root.Remove(temporary)
		if request.Temporary {
			if file, err := root.Open(request.Name); err == nil {
				result.CacheID, _ = ownedCache(file, result.SHA256)
				_ = file.Close()
			}
		}
		if request.requireOwner && result.CacheID == "" {
			return Result{}, Error{Code: "iso_cache_unavailable"}
		}
		return result, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return Result{}, Error{Code: "iso_storage_unavailable"}
	}
	file, err := root.OpenFile(temporary, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return Result{}, Error{Code: "iso_storage_unavailable"}
	}
	defer file.Close()
	if state.SHA256 == "" {
		if err := d.transfer(ctx, root, file, recordPath, request, client, &state, report); err != nil {
			return Result{}, err
		}
	}
	expected := request.SHA256
	if expected == "" {
		expected = state.SHA256
	}
	result, err := inspectDownload(ctx, root, temporary, expected, request.SHA512, request.Signature)
	if err != nil {
		var failure Error
		if errors.As(err, &failure) && (failure.Code == "iso_checksum" || failure.Code == "iso_format" || failure.Code == "iso_signature") {
			_ = root.Remove(temporary)
			_ = root.Remove(recordPath)
		}
		return Result{}, err
	}
	state.SHA256 = result.SHA256
	if err := d.saveReceipt(root, recordPath, state); err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if err := file.Chmod(0644); err != nil {
		return Result{}, Error{Code: "iso_storage_unavailable"}
	}
	if request.Temporary {
		result.CacheID = registerOwnedCache(file, result.SHA256)
	}
	if request.requireOwner && result.CacheID == "" {
		return Result{}, Error{Code: "iso_cache_unavailable"}
	}
	if err := file.Close(); err != nil {
		return Result{}, Error{Code: "iso_storage_unavailable"}
	}
	if err := root.Link(temporary, request.Name); err != nil {
		if errors.Is(err, os.ErrExist) {
			return Result{}, Error{Code: "iso_conflict"}
		}
		return Result{}, Error{Code: "iso_storage_unavailable"}
	}
	_ = root.Remove(temporary)
	result.Name, result.Verified = request.Name, request.SHA256 != ""
	return result, nil
}

func loadReceipt(root *os.Root, name string) (receipt, error) {
	file, err := root.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		return receipt{}, nil
	}
	if err != nil {
		return receipt{}, Error{Code: "iso_storage_unavailable"}
	}
	defer file.Close()
	var state receipt
	decoder := json.NewDecoder(io.LimitReader(file, 8192))
	if decoder.Decode(&state) != nil || decoder.Decode(new(any)) != io.EOF ||
		!ValidChecksum(state.Request) || (state.SHA256 != "" && !ValidChecksum(state.SHA256)) {
		return receipt{}, Error{Code: "iso_conflict"}
	}
	return state, nil
}

func (d *Downloader) saveReceipt(root *os.Root, name string, value receipt) error {
	return saveMediaRecord(root, incomingDirectory, name, value)
}

func saveMediaRecord(root *os.Root, directory, name string, value any) error {
	relative := filepath.Join(directory, "record-"+compute.NewID())
	temp, err := root.OpenFile(relative, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Error{Code: "iso_storage_unavailable"}
	}
	defer root.Remove(relative)
	defer temp.Close()
	if err := json.NewEncoder(temp).Encode(value); err != nil {
		return Error{Code: "iso_storage_unavailable"}
	}
	for _, step := range []func() error{temp.Sync, temp.Close, func() error { return root.Rename(relative, name) }} {
		if step() != nil {
			return Error{Code: "iso_storage_unavailable"}
		}
	}
	return nil
}

func inspect(ctx context.Context, root *os.Root, path, expected string) (Result, error) {
	return inspectDownload(ctx, root, path, expected, "", nil)
}

func inspectDownload(ctx context.Context, root *os.Root, path, expected256, expected512 string, signature *PublisherSignature) (Result, error) {
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return Result{}, Error{Code: "iso_storage_unavailable"}
	}
	file, err := root.Open(path)
	if err != nil {
		return Result{}, Error{Code: "iso_storage_unavailable"}
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return Result{}, Error{Code: "iso_conflict"}
	}
	if !compute.ValidISOImage(file, info.Size()) {
		return Result{}, Error{Code: "iso_format"}
	}
	hash256, hash512 := sha256.New(), sha512.New()
	var digests io.Writer = hash256
	if expected512 != "" {
		digests = io.MultiWriter(hash256, hash512)
	}
	if _, err := io.Copy(digests, contextReader{ctx, file}); err != nil {
		return Result{}, err
	}
	result := Result{Name: path, Bytes: info.Size(), SHA256: hex.EncodeToString(hash256.Sum(nil))}
	if expected256 != "" && expected256 != result.SHA256 {
		return Result{}, Error{Code: "iso_checksum"}
	}
	if expected512 != "" {
		result.SHA512 = hex.EncodeToString(hash512.Sum(nil))
		if result.SHA512 != expected512 {
			return Result{}, Error{Code: "iso_checksum"}
		}
	}
	if signature != nil {
		if err := signature.verify(ctx, file); err != nil {
			return Result{}, err
		}
		result.Signer = signature.Fingerprint
	}
	after, err := file.Stat()
	if err != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return Result{}, Error{Code: "iso_conflict"}
	}
	return result, nil
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(buffer)
}

func (d *Downloader) transfer(ctx context.Context, root *os.Root, file *os.File, path string, input Request, client *http.Client, state *receipt, report func(Progress) error) error {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return Error{Code: "iso_storage_unavailable"}
	}
	start := info.Size()
	if state.ETag == "" && input.SHA256 == "" {
		start = 0
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, input.URL, nil)
	if err != nil {
		return Error{Code: "invalid_iso_source"}
	}
	request.Header.Set("Accept-Encoding", "identity")
	if input.Auth != nil {
		if input.Auth.Kind == "basic" {
			request.SetBasicAuth(input.Auth.Username, input.Auth.Secret)
		} else {
			request.Header.Set("Authorization", "Bearer "+input.Auth.Secret)
		}
	}
	if start > 0 {
		request.Header.Set("Range", "bytes="+strconv.FormatInt(start, 10)+"-")
		if state.ETag != "" {
			request.Header.Set("If-Range", state.ETag)
		}
	}
	response, err := client.Do(request)
	if err != nil {
		var policy Error
		if errors.As(err, &policy) {
			return policy
		}
		return Error{Code: "iso_source_unavailable"}
	}
	defer response.Body.Close()
	encoding := strings.ToLower(response.Header.Get("Content-Encoding"))
	if encoding != "" && encoding != "identity" {
		return Error{Code: "iso_source_response"}
	}
	total := response.ContentLength
	if response.StatusCode == http.StatusPartialContent && start > 0 {
		etag := strongETag(response.Header.Get("ETag"))
		total = fullRange(response.Header.Get("Content-Range"), start, response.ContentLength)
		if total <= start || (state.ETag != "" && etag != "" && etag != state.ETag) {
			return resetPartial(file, root, path)
		}
	} else {
		switch response.StatusCode {
		case http.StatusOK:
			start = 0
		case http.StatusRequestedRangeNotSatisfiable:
			return resetPartial(file, root, path)
		case http.StatusNotFound, http.StatusGone:
			return Error{Code: "iso_source_missing"}
		case http.StatusUnauthorized, http.StatusForbidden:
			return Error{Code: "iso_source_denied"}
		default:
			return Error{Code: "iso_source_unavailable"}
		}
	}
	if start == 0 {
		state.ETag = strongETag(response.Header.Get("ETag"))
		if err := file.Truncate(0); err != nil {
			return Error{Code: "iso_storage_unavailable"}
		}
	}
	if err := d.saveReceipt(root, path, *state); err != nil {
		return err
	}
	if _, err := file.Seek(start, io.SeekStart); err != nil {
		return Error{Code: "iso_storage_unavailable"}
	}
	return d.writeImage(ctx, file, response.Body, start, total, input.MiBPerSecond, report)
}

func resetPartial(file *os.File, root *os.Root, path string) error {
	if err := file.Truncate(0); err != nil {
		return Error{Code: "iso_storage_unavailable"}
	}
	if err := root.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Error{Code: "iso_storage_unavailable"}
	}
	return Error{Code: "iso_transfer_interrupted"}
}

func strongETag(value string) string {
	if len(value) < 2 || len(value) > 1024 || value[0] != '"' || value[len(value)-1] != '"' {
		return ""
	}
	return value
}

func fullRange(value string, offset, length int64) int64 {
	ranges, ok := strings.CutPrefix(value, "bytes ")
	if !ok {
		return -1
	}
	limits, size, ok := strings.Cut(ranges, "/")
	if !ok {
		return -1
	}
	first, last, ok := strings.Cut(limits, "-")
	if !ok {
		return -1
	}
	begin, beginErr := strconv.ParseInt(first, 10, 64)
	end, endErr := strconv.ParseInt(last, 10, 64)
	total, totalErr := strconv.ParseInt(size, 10, 64)
	if beginErr != nil || endErr != nil || totalErr != nil || begin != offset || total <= offset ||
		end != total-1 || (length >= 0 && length != total-offset) {
		return -1
	}
	return total
}

func (d *Downloader) availableSpace() (uint64, error) {
	const reserveBytes = 256 << 20
	available, err := freeSpace(d.directory)
	if err != nil {
		return 0, Error{Code: "iso_storage_unavailable"}
	}
	if available <= reserveBytes {
		return 0, Error{Code: "iso_disk_space"}
	}
	return available - reserveBytes, nil
}

func (d *Downloader) writeImage(ctx context.Context, file *os.File, source io.Reader, offset, total, rate int64, report func(Progress) error) error {
	available, err := d.availableSpace()
	if err != nil {
		return err
	}
	if total >= 0 && uint64(total-offset) > available {
		return Error{Code: "iso_disk_space"}
	}
	read := make([]byte, 256*1024)
	started := time.Now()
	last := started
	written := offset
	if err := report(Progress{Bytes: offset, Total: max(total, 0)}); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := source.Read(read)
		if n > 0 {
			if total >= 0 && int64(n) > total-written {
				return Error{Code: "iso_source_response"}
			}
			if uint64(n) > available {
				return Error{Code: "iso_disk_space"}
			}
			if _, err := file.Write(read[:n]); err != nil {
				return Error{Code: "iso_disk_space"}
			}
			written += int64(n)
			available -= uint64(n)
			if rate > 0 {
				target := time.Duration(float64(written-offset) / float64(rate<<20) * float64(time.Second))
				if err := limitRate(ctx, target-time.Since(started)); err != nil {
					return err
				}
			}
			if time.Since(last) >= time.Second {
				bps := int64(float64(written-offset) / max(time.Since(started).Seconds(), 0.001))
				if err := report(Progress{Bytes: written, Total: max(total, 0), BytesPerSecond: bps}); err != nil {
					return err
				}
				last = time.Now()
				available, err = d.availableSpace()
				if err != nil {
					return err
				}
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) || (total >= 0 && written != total) {
				_ = file.Sync()
				return Error{Code: "iso_transfer_interrupted"}
			}
			break
		}
	}
	if err := file.Sync(); err != nil {
		return Error{Code: "iso_storage_unavailable"}
	}
	return report(Progress{Bytes: written, Total: written})
}

func limitRate(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

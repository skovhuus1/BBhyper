package backup

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/host-os"
)

type nativeBackupReceiver struct {
	directory         *Repository
	rebootReservation string
}

func nativeExportPath(path string) (string, string, bool) {
	suffix, ok := strings.CutPrefix(path, nativeBackupPath)
	id, object, split := strings.Cut(suffix, "/")
	return id, object, ok && split && ValidID(id) && !strings.ContainsRune(object, '/')
}

func nativeArchive(name string) bool {
	if id, ok := strings.CutSuffix(name, ".bbh.age"); ok {
		return ValidID(id)
	}
	id, ok := strings.CutSuffix(name, platformMetadataBundleSuffix)
	return ok && ValidID(id)
}

func (s nativeBackupReceiver) authorize(id, token string) (nativeBackupExportConfig, bool) {
	config, err := readNativeBackupConfiguration(s.directory.root)
	if err != nil || !config.Enabled {
		return nativeBackupExportConfig{}, false
	}
	index := config.export(id)
	if index < 0 {
		return nativeBackupExportConfig{}, false
	}
	export := config.Exports[index]
	digest := sha256.Sum256([]byte(token))
	return export, export.Enabled && subtle.ConstantTimeCompare(digest[:], export.TokenHash[:]) == 1
}

func (s nativeBackupReceiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, name, valid := nativeExportPath(r.URL.Path)
	if !valid || r.URL.EscapedPath() != r.URL.Path || r.URL.RawQuery != "" || r.URL.ForceQuery {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !bearer || !nativeBackupToken.MatchString(token) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	export, allowed := s.authorize(id, token)
	if !allowed {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	directory, err := openNativeBackupExport(s.directory.root, id)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	defer directory.Close()
	w.Header().Set(nativeBackupHeader, nativeBackupVersion)
	if r.Method == http.MethodPut || r.Method == "MOVE" || r.Method == http.MethodDelete ||
		(r.Method == http.MethodGet && name != webDAVRepositoryMarker) {
		reservation := s.rebootReservation
		if reservation == "" {
			reservation = "/" + hostos.RebootReservation
		}
		lease, err := beginNativeTransfer(s.directory, reservation)
		if err != nil {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(nativeBackupStatus(err))
			return
		}
		defer lease.Close()
	}
	status := http.StatusMethodNotAllowed
	switch r.Method {
	case "PROPFIND":
		status = nativeBackupProperties(w, r, directory, name, export)
	case http.MethodGet, http.MethodHead:
		status = nativeBackupRead(w, r, directory, id, name)
	case http.MethodPut:
		status = s.put(w, r, directory, export, token, name)
	case "MOVE":
		status = s.move(w, r, directory, id, token, name)
	case http.MethodDelete:
		if nativeBackupStage.MatchString(name) {
			if status := lockNativeBackupExport(w, directory); status != 0 {
				w.WriteHeader(status)
				return
			}
			status = s.commit(w, id, token, http.StatusNoContent, func() error {
				if err := directory.root.Remove(name); err != nil {
					return err
				}
				return directory.dir.Sync()
			})
		}
	}
	if status != 0 {
		w.WriteHeader(status)
	}
}

func nativeBackupProperties(w http.ResponseWriter, r *http.Request, directory *Repository, name string, export nativeBackupExportConfig) int {
	if name != "" || r.Header.Get("Depth") != "0" {
		return http.StatusMethodNotAllowed
	}
	if r.ContentLength < 0 || r.ContentLength > 4096 {
		return http.StatusRequestEntityTooLarge
	}
	capacity, err := nativeBackupAvailable(directory, export.LimitBytes, false)
	if err != nil {
		return http.StatusServiceUnavailable
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusMultiStatus)
	fmt.Fprintf(w, `<d:multistatus xmlns:d="DAV:"><d:response><d:href>%s</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype><d:quota-available-bytes>%d</d:quota-available-bytes></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`, r.URL.Path, capacity)
	return 0
}

func nativeBackupRead(w http.ResponseWriter, r *http.Request, directory *Repository, id, name string) int {
	if name == webDAVRepositoryMarker {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Length", "37")
		if r.Method == http.MethodGet {
			fmt.Fprintln(w, id)
			return 0
		}
		return http.StatusOK
	}
	if !nativeArchive(name) && !nativeBackupStage.MatchString(name) {
		return http.StatusNotFound
	}
	file, err := directory.root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nativeBackupStatus(err)
	}
	defer file.Close()
	info, err := privateStat(file, unix.S_IFREG)
	if err != nil || info.Nlink != 1 {
		return http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	controller := http.NewResponseController(w)
	http.ServeContent(nativeBackupTimedWriter{ResponseWriter: w, controller: controller}, r, name,
		time.Unix(info.Mtim.Sec, info.Mtim.Nsec), file)
	_ = controller.SetWriteDeadline(time.Time{})
	return 0
}

func (s nativeBackupReceiver) put(w http.ResponseWriter, r *http.Request, directory *Repository, export nativeBackupExportConfig, token, name string) int {
	if !nativeBackupStage.MatchString(name) {
		return http.StatusMethodNotAllowed
	}
	if r.ContentLength <= 0 {
		return http.StatusLengthRequired
	}
	if status := lockNativeBackupExport(w, directory); status != 0 {
		return status
	}
	capacity, err := nativeBackupAvailable(directory, export.LimitBytes, true)
	if err != nil {
		return nativeBackupStatus(err)
	}
	if uint64(r.ContentLength) > capacity {
		return http.StatusInsufficientStorage
	}
	fd, err := unix.Openat(int(directory.dir.Fd()), ".", unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nativeBackupStatus(err)
	}
	file := os.NewFile(uintptr(fd), "native backup upload")
	defer file.Close()
	controller := http.NewResponseController(w)
	n, err := Copy(r.Context(), &nativeBackupDiskWriter{file: file, directory: directory.dir},
		nativeBackupTimedReader{Reader: r.Body, controller: controller})
	_ = controller.SetReadDeadline(time.Time{})
	if err != nil || n != r.ContentLength {
		if errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT) {
			return http.StatusInsufficientStorage
		}
		return http.StatusBadRequest
	}
	if err := file.Sync(); err != nil {
		return nativeBackupStatus(err)
	}
	return s.commit(w, export.ID, token, http.StatusCreated, func() error {
		return publishFile(directory.dir, name, file)
	})
}

func (s nativeBackupReceiver) move(w http.ResponseWriter, r *http.Request, directory *Repository, id, token, source string) int {
	if !nativeBackupStage.MatchString(source) || r.Header.Get("Overwrite") != "F" {
		return http.StatusMethodNotAllowed
	}
	target, err := url.Parse(r.Header.Get("Destination"))
	if err != nil || target.Scheme != "https" || !strings.EqualFold(target.Host, r.Host) || target.User != nil ||
		target.RawQuery != "" || target.ForceQuery || target.Fragment != "" || target.EscapedPath() != target.Path {
		return http.StatusBadRequest
	}
	export, name, ok := nativeExportPath(target.Path)
	if !ok || export != id || source == name || !nativeArchive(name) && !nativeBackupStage.MatchString(name) {
		return http.StatusForbidden
	}
	if status := lockNativeBackupExport(w, directory); status != 0 {
		return status
	}
	return s.commit(w, id, token, http.StatusCreated, func() error {
		dir := int(directory.dir.Fd())
		if err := unix.Renameat2(dir, source, dir, name, unix.RENAME_NOREPLACE); err != nil {
			return err
		}
		return directory.dir.Sync()
	})
}

func lockNativeBackupExport(w http.ResponseWriter, directory *Repository) int {
	if err := tryBackupLock(directory.dir, unix.LOCK_EX); err != nil {
		if errors.Is(err, ErrBusy) {
			w.Header().Set("Retry-After", "2")
		}
		return nativeBackupStatus(err)
	}
	return 0
}

func (s nativeBackupReceiver) commit(w http.ResponseWriter, id, token string, success int, action func() error) int {
	lock, err := s.directory.lock(unix.LOCK_SH)
	if err != nil {
		if errors.Is(err, ErrBusy) {
			w.Header().Set("Retry-After", "2")
		}
		return nativeBackupStatus(err)
	}
	defer lock.Close()
	if _, allowed := s.authorize(id, token); !allowed {
		return http.StatusUnauthorized
	}
	if err := action(); err != nil {
		return nativeBackupStatus(err)
	}
	return success
}

func nativeBackupStatus(err error) int {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return http.StatusNotFound
	case errors.Is(err, os.ErrExist):
		return http.StatusPreconditionFailed
	case errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return http.StatusInsufficientStorage
	case errors.Is(err, ErrBusy):
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func nativeBackupFree(directory *os.File) (uint64, error) {
	var stats unix.Statfs_t
	if err := unix.Fstatfs(int(directory.Fd()), &stats); err != nil {
		return 0, err
	}
	// Preserve enough local space for the node to keep running.
	const reserve = 1 << 30
	free := stats.Bavail * uint64(stats.Bsize)
	return free - min(free, reserve), nil
}

func nativeBackupAvailable(directory *Repository, limit uint64, cleanup bool) (uint64, error) {
	free, err := nativeBackupFree(directory.dir)
	if err != nil {
		return 0, err
	}
	if limit == 0 && !cleanup {
		return free, nil
	}
	cutoff := time.Now().Add(-24 * time.Hour)
	for {
		entries, err := directory.dir.ReadDir(256)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, err
		}
		for _, entry := range entries {
			stage := nativeBackupStage.MatchString(entry.Name())
			if !stage && (limit == 0 || !nativeArchive(entry.Name())) {
				continue
			}
			file, err := entry.Info()
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || !file.Mode().IsRegular() {
				return 0, errors.Join(err, ErrNativeBackupNode)
			}
			if cleanup && stage && file.ModTime().Before(cutoff) {
				if err := directory.root.Remove(entry.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
					return 0, err
				}
				continue
			}
			if limit != 0 {
				limit -= min(limit, uint64(file.Size()))
				if limit == 0 {
					return 0, nil
				}
			}
		}
	}
	if limit != 0 {
		free = min(free, limit)
	}
	return free, nil
}

type nativeBackupDiskWriter struct {
	file      *os.File
	directory *os.File
	remaining uint64
}

func (w *nativeBackupDiskWriter) Write(data []byte) (int, error) {
	if w.remaining < uint64(len(data)) {
		free, err := nativeBackupFree(w.directory)
		if err != nil {
			return 0, err
		}
		w.remaining = min(4<<20, free)
		if w.remaining < uint64(len(data)) {
			return 0, unix.ENOSPC
		}
	}
	n, err := w.file.Write(data)
	w.remaining -= uint64(n)
	return n, err
}

type nativeBackupTimedReader struct {
	io.Reader
	controller *http.ResponseController
}

func (r nativeBackupTimedReader) Read(buffer []byte) (int, error) {
	_ = r.controller.SetReadDeadline(time.Now().Add(2 * time.Minute))
	return r.Reader.Read(buffer)
}

type nativeBackupTimedWriter struct {
	http.ResponseWriter
	controller *http.ResponseController
}

func (w nativeBackupTimedWriter) Write(buffer []byte) (int, error) {
	_ = w.controller.SetWriteDeadline(time.Now().Add(2 * time.Minute))
	return w.ResponseWriter.Write(buffer)
}

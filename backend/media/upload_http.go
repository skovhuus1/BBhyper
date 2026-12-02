package media

import (
	"io"
	"net/http"
	"strconv"
)

const UploadOffsetHeader = "Upload-Offset"

func ReadUploadChunk(w http.ResponseWriter, r *http.Request) (int64, []byte, error) {
	invalid := Error{Code: "invalid_iso_upload"}
	if r.Header.Get("Content-Type") != "application/octet-stream" || r.Header.Get("Content-Encoding") != "" ||
		r.ContentLength > UploadChunkBytes || r.ContentLength == 0 {
		return 0, nil, invalid
	}
	offset, err := strconv.ParseInt(r.Header.Get(UploadOffsetHeader), 10, 64)
	if err != nil || offset < 0 || offset >= MaxUploadBytes || offset%UploadChunkBytes != 0 {
		return 0, nil, invalid
	}
	body := http.MaxBytesReader(w, r.Body, UploadChunkBytes)
	defer body.Close()
	chunk, err := io.ReadAll(body)
	if err != nil || len(chunk) == 0 {
		return 0, nil, invalid
	}
	return offset, chunk, nil
}

func (e Error) UploadHTTPStatus() int {
	switch e.Code {
	case "invalid_iso_upload", "iso_checksum", "iso_format":
		return http.StatusBadRequest
	case "host_not_found", "iso_upload_missing":
		return http.StatusNotFound
	case "iso_conflict", "iso_upload_offset", "iso_upload_limit":
		return http.StatusConflict
	case "iso_disk_space":
		return http.StatusInsufficientStorage
	default:
		return http.StatusServiceUnavailable
	}
}

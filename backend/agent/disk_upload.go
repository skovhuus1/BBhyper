package agent

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"virtualization-platform/compute-engine"
)

const diskUploadPath = "/v1/disk-uploads/"

func registerDiskUploads(mux *http.ServeMux, agentID string) {
	slots := make(chan struct{}, 2)
	mux.HandleFunc("PUT "+diskUploadPath+"{key}", func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) || r.Header.Get("X-BBHyper-Agent-ID") != agentID {
			writeVM(w, 403, VMError{"vm_import_unavailable"})
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			writeVM(w, 503, VMError{"host_busy"})
			return
		}
		key, format, action := r.PathValue("key"), r.Header.Get("Upload-Format"), r.Header.Get("Upload-Action")
		offset, err := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
		if err != nil || compute.DiskUploadName(key, format) == "" || r.ContentLength < 0 || r.ContentLength > compute.DiskUploadChunk || r.Header.Get("Content-Type") != "application/octet-stream" {
			writeVM(w, 400, VMError{"invalid_vm_import"})
			return
		}
		chunk, err := io.ReadAll(http.MaxBytesReader(w, r.Body, compute.DiskUploadChunk))
		if err != nil || int64(len(chunk)) != r.ContentLength {
			writeVM(w, 400, VMError{"invalid_vm_import"})
			return
		}
		if err = compute.WriteDiskUpload(r.Context(), key, format, offset, chunk, action); err != nil {
			writeVM(w, 409, VMError{compute.VMImportErrorCode(err)})
			return
		}
		writeVM(w, 200, vmImportArchiveProgress{Offset: offset + int64(len(chunk))})
	})
}

func (c *Client) WriteDiskUpload(ctx context.Context, agentID, key, format string, offset int64, data []byte, action string) error {
	if !ValidID(agentID) || compute.DiskUploadName(key, format) == "" {
		return ErrProtocol
	}
	req, err := http.NewRequestWithContext(ctx, "PUT", c.endpoint+diskUploadPath+key, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("X-BBHyper-Agent-ID", agentID)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Upload-Format", format)
	req.Header.Set("Upload-Action", action)
	req.Header.Set("Upload-Offset", strconv.FormatInt(offset, 10))
	var response vmImportArchiveProgress
	if err = requestJSON(c.client, req, &response, 4096); err != nil {
		return err
	}
	if response.Offset != offset+int64(len(data)) {
		return ErrProtocol
	}
	return nil
}

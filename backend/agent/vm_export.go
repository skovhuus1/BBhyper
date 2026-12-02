package agent

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"virtualization-platform/compute-engine"
)

const VMExportDownloadTimeout = 12 * time.Hour

func (l Linux) ExportVM(ctx context.Context, id string, input compute.VMExportSpec) (compute.VMExportStatus, error) {
	result, err := compute.DispatchVMExport(ctx, id, input)
	if err != nil {
		if code := compute.VMExportErrorCode(err); code != "vm_export_failed" {
			err = VMError{code}
		}
	}
	return result, err
}

func exportArchiveHandler(agentID string, open func(string) (*os.File, compute.VMExportArtifact, error)) http.HandlerFunc {
	slot := make(chan struct{}, 2)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
			writeVM(w, http.StatusForbidden, VMError{"vm_export_unavailable"})
			return
		}
		if !ValidID(r.PathValue("id")) || r.Header.Get("X-BBHyper-Agent-ID") != agentID {
			http.NotFound(w, r)
			return
		}
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		default:
			writeVM(w, http.StatusServiceUnavailable, VMError{"host_busy"})
			return
		}
		file, result, err := open(r.PathValue("id"))
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, compute.ErrExportConflict) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			writeVM(w, http.StatusServiceUnavailable, VMError{"vm_export_unavailable"})
			return
		}
		defer file.Close()
		if !result.Valid() {
			writeVM(w, http.StatusServiceUnavailable, VMError{"vm_export_unavailable"})
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(VMExportDownloadTimeout))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("ETag", exportETag(result))
		http.ServeContent(w, r, "machine.ova", time.Time{}, file)
	}
}

func (c *Client) ExportVM(ctx context.Context, agentID, id string, spec compute.VMExportSpec) (compute.VMExportStatus, error) {
	var result compute.VMExportStatus
	if !ValidID(id) || !spec.Valid() {
		return result, VMError{"invalid_vm_export"}
	}
	if err := c.jsonOperation(ctx, agentID, "/v1/vm-exports/"+id, spec, &result); err != nil {
		return result, err
	}
	if !result.Valid() {
		return result, ErrProtocol
	}
	return result, nil
}

func (c *Client) VMExportDownload(r *http.Request, agentID, id string, artifact compute.VMExportArtifact) (*http.Response, error) {
	if !ValidID(id) || !artifact.Valid() || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return nil, ErrProtocol
	}
	request, err := http.NewRequestWithContext(r.Context(), r.Method, c.endpoint+"/v1/vm-exports/"+id, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("X-BBHyper-Agent-ID", agentID)
	request.Header.Set("Accept-Encoding", "identity")
	for _, header := range []string{"Range", "If-Range", "If-None-Match", "If-Match"} {
		if value := r.Header.Get(header); value != "" {
			request.Header.Set(header, value)
		}
	}
	client := *c.client
	client.Timeout = VMExportDownloadTimeout
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	switch response.StatusCode {
	case http.StatusOK, http.StatusPartialContent:
		if response.Header.Get("ETag") == exportETag(artifact) && response.Header.Get("Content-Encoding") == "" &&
			response.ContentLength > 0 && response.ContentLength <= artifact.Bytes &&
			(response.StatusCode == http.StatusPartialContent || response.ContentLength == artifact.Bytes) {
			return response, nil
		}
		response.Body.Close()
		return nil, ErrProtocol
	case http.StatusNotModified, http.StatusPreconditionFailed, http.StatusRequestedRangeNotSatisfiable:
		return response, nil
	default:
		response.Body.Close()
		return nil, &HTTPError{Status: response.StatusCode}
	}
}

func exportETag(artifact compute.VMExportArtifact) string { return `"sha256-` + artifact.SHA256 + `"` }

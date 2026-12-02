package agent

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"virtualization-platform/compute-engine"
)

const VMImportTransferRequired = "vm_import_transfer_required"
const vmImportArchivePath = "/v1/vm-import-archives/"
const vmImportArchiveOffsetHeader = "Upload-Offset"

type vmImportArchiveProgress struct {
	Offset int64 `json:"offset"`
}

func registerVMImportArchives(mux *http.ServeMux, agentID string) {
	requireController := func(handler http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !verifiedControllerTLS(r) {
				writeVM(w, http.StatusForbidden, VMError{"vm_import_unavailable"})
				return
			}
			handler(w, r)
		}
	}
	slots := make(chan struct{}, 2)
	probe := func(_ context.Context, id string, _ struct{}) (vmImportArchiveProgress, error) {
		offset, err := compute.VMImportArchiveOffset(id)
		return vmImportArchiveProgress{Offset: offset}, vmImportArchiveError(err)
	}
	mux.HandleFunc("PUT "+vmImportArchivePath+"{id}/offset", requireController(operationHandler(agentID, make(chan struct{}, 2),
		"invalid_vm_import", probe, func(_ string, _ struct{}) bool { return true })))
	mux.HandleFunc("PUT "+vmImportArchivePath+"{id}", requireController(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-BBHyper-Agent-ID") != agentID {
			writeVM(w, http.StatusConflict, VMError{"host_identity"})
			return
		}
		id := r.PathValue("id")
		offset, err := strconv.ParseInt(r.Header.Get(vmImportArchiveOffsetHeader), 10, 64)
		if err != nil || offset < 0 || offset%compute.VMImportChunkBytes != 0 || !ValidID(id) ||
			r.ContentLength <= 0 || r.ContentLength > compute.VMImportChunkBytes ||
			r.Header.Get("Content-Type") != "application/octet-stream" || r.Header.Get("Content-Encoding") != "" {
			writeVM(w, http.StatusBadRequest, VMError{"invalid_vm_import"})
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			writeVM(w, http.StatusServiceUnavailable, VMError{"host_busy"})
			return
		}
		deadline := time.Now().Add(40 * time.Second)
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(deadline)
		_ = controller.SetWriteDeadline(deadline)
		ctx, cancel := context.WithDeadline(r.Context(), deadline)
		defer cancel()
		body := http.MaxBytesReader(w, r.Body, compute.VMImportChunkBytes)
		defer body.Close()
		chunk, err := io.ReadAll(body)
		if err != nil || int64(len(chunk)) != r.ContentLength {
			writeVM(w, http.StatusServiceUnavailable, VMError{"host_unavailable"})
			return
		}
		committed, err := compute.AppendVMImportArchive(ctx, id, offset, chunk)
		if err != nil {
			var failure VMError
			if errors.As(vmImportArchiveError(err), &failure) {
				writeVM(w, http.StatusConflict, failure)
			} else {
				writeVM(w, http.StatusServiceUnavailable, VMError{"host_unavailable"})
			}
			return
		}
		writeVM(w, http.StatusOK, vmImportArchiveProgress{Offset: committed})
	}))
}

func vmImportArchiveError(err error) error {
	if err != nil {
		if code := compute.VMImportErrorCode(err); code != "vm_import_failed" {
			return VMError{code}
		}
	}
	return err
}

func (c *Client) VMImportArchiveOffset(ctx context.Context, agentID, id string, size int64) (int64, error) {
	if !ValidID(agentID) || !ValidID(id) || size <= 0 {
		return 0, ErrProtocol
	}
	var response vmImportArchiveProgress
	if err := c.jsonOperation(ctx, agentID, vmImportArchivePath+id+"/offset", struct{}{}, &response); err != nil {
		return 0, err
	}
	if !compute.ValidVMImportOffset(response.Offset, size) {
		return 0, ErrProtocol
	}
	return response.Offset, nil
}

func (c *Client) AppendVMImportArchive(ctx context.Context, agentID, id string, offset, length int64, source io.Reader) error {
	if !ValidID(agentID) || !ValidID(id) || offset < 0 || offset%compute.VMImportChunkBytes != 0 ||
		length <= 0 || length > compute.VMImportChunkBytes {
		return ErrProtocol
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, c.endpoint+vmImportArchivePath+id, io.LimitReader(source, length))
	if err != nil {
		return err
	}
	request.ContentLength = length
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("X-BBHyper-Agent-ID", agentID)
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set(vmImportArchiveOffsetHeader, strconv.FormatInt(offset, 10))
	var response vmImportArchiveProgress
	if err := requestJSON(c.client, request, &response, 4096); err != nil {
		return err
	}
	if response.Offset != offset+length {
		return ErrProtocol
	}
	return nil
}

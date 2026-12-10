package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"virtualization-platform/backend/media"
)

type uploadControl struct {
	Owner   media.UploadOwner   `json:"owner"`
	Request media.UploadRequest `json:"request"`
}

func registerISOUploads(mux *http.ServeMux, agentID string, importer *media.Downloader) {
	const userHeader = "X-BBHyper-Upload-User"
	const organizationHeader = "X-BBHyper-Upload-Organization"
	authorized := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("X-BBHyper-Agent-ID") != agentID {
			writeVM(w, http.StatusConflict, VMError{"host_identity"})
			return false
		}
		if !ValidID(r.PathValue("id")) {
			writeVM(w, http.StatusBadRequest, media.Error{Code: "invalid_iso_upload"})
			return false
		}
		return true
	}
	mux.HandleFunc("PUT /v1/iso-uploads/{id}/state", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		body := http.MaxBytesReader(w, r.Body, 4096)
		defer body.Close()
		decoder := json.NewDecoder(body)
		decoder.DisallowUnknownFields()
		var input uploadControl
		if r.Header.Get("Content-Type") != "application/json" || decoder.Decode(&input) != nil ||
			decoder.Decode(new(any)) != io.EOF || !input.Owner.Valid() || !input.Request.Valid() {
			writeVM(w, http.StatusBadRequest, media.Error{Code: "invalid_iso_upload"})
			return
		}
		ctx := r.Context()
		if input.Request.Action == "finish" {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(media.UploadTimeout + 5*time.Second))
			var stop context.CancelFunc
			ctx, stop = context.WithTimeout(ctx, media.UploadTimeout)
			defer stop()
		}
		result, err := importer.ManageUpload(ctx, r.PathValue("id"), input.Owner, input.Request)
		writeUploadResult(w, result, err)
	})
	chunkSlots := make(chan struct{}, 4)
	mux.HandleFunc("PUT /v1/iso-uploads/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		owner := media.UploadOwner{User: r.Header.Get(userHeader), Organization: r.Header.Get(organizationHeader)}
		if !owner.Valid() {
			writeVM(w, http.StatusBadRequest, media.Error{Code: "invalid_iso_upload"})
			return
		}
		select {
		case chunkSlots <- struct{}{}:
			defer func() { <-chunkSlots }()
		default:
			writeVM(w, http.StatusServiceUnavailable, media.Error{Code: "host_busy"})
			return
		}
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(time.Now().Add(40 * time.Second))
		_ = controller.SetWriteDeadline(time.Now().Add(48 * time.Second))
		offset, data, err := media.ReadUploadChunk(w, r)
		if err != nil {
			writeUploadResult(w, media.UploadStatus{}, err)
			return
		}
		result, err := importer.AppendUploadAt(r.Context(), r.PathValue("id"), owner, r.Header.Get(media.UploadStorageHeader), offset, data)
		writeUploadResult(w, result, err)
	})
}

func writeUploadResult(w http.ResponseWriter, result media.UploadStatus, err error) {
	if err == nil {
		writeVM(w, http.StatusOK, result)
		return
	}
	var failure media.Error
	if !errors.As(err, &failure) {
		failure = media.Error{Code: "iso_transfer_interrupted"}
	}
	writeVM(w, failure.UploadHTTPStatus(), failure)
}

func (c *Client) ManageISOUpload(ctx context.Context, agentID, id string, owner media.UploadOwner, input media.UploadRequest) (media.UploadStatus, error) {
	if !ValidID(agentID) || !ValidID(id) || !owner.Valid() || !input.Valid() {
		return media.UploadStatus{}, media.Error{Code: "invalid_iso_upload"}
	}
	request, err := c.operationRequest(ctx, agentID, "/v1/iso-uploads/"+id+"/state", uploadControl{Owner: owner, Request: input})
	if err != nil {
		return media.UploadStatus{}, err
	}
	client := c.client
	if input.Action == "finish" {
		client = c.longClient(media.UploadTimeout)
		defer client.CloseIdleConnections()
	}
	status, err := requestUpload(client, request)
	if err == nil && status.Result != nil && status.Result.StorageID != input.StorageID {
		return media.UploadStatus{}, ErrProtocol
	}
	if err == nil && (input.Action == "finish" && status.Result == nil || input.Action == "begin" &&
		(status.Size != input.Size || status.Result != nil && (status.Result.Name != input.Name ||
			input.SHA256 != "" && (!status.Result.Verified || status.Result.SHA256 != input.SHA256)))) {
		return media.UploadStatus{}, ErrProtocol
	}
	return status, err
}

func (c *Client) AppendISOUpload(ctx context.Context, agentID, id string, owner media.UploadOwner, offset int64, chunk []byte) (media.UploadStatus, error) {
	return c.AppendISOUploadAt(ctx, agentID, id, owner, "", offset, chunk)
}

func (c *Client) AppendISOUploadAt(ctx context.Context, agentID, id string, owner media.UploadOwner, storageID string, offset int64, chunk []byte) (media.UploadStatus, error) {
	if !ValidID(agentID) || !ValidID(id) || !owner.Valid() || storageID != "" && !ValidID(storageID) {
		return media.UploadStatus{}, media.Error{Code: "invalid_iso_upload"}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, c.endpoint+"/v1/iso-uploads/"+id, bytes.NewReader(chunk))
	if err != nil {
		return media.UploadStatus{}, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("X-BBHyper-Agent-ID", agentID)
	request.Header.Set("X-BBHyper-Upload-User", owner.User)
	request.Header.Set("X-BBHyper-Upload-Organization", owner.Organization)
	if storageID != "" {
		request.Header.Set(media.UploadStorageHeader, storageID)
	}
	request.Header.Set(media.UploadOffsetHeader, strconv.FormatInt(offset, 10))
	status, err := requestUpload(c.client, request)
	if err == nil && (status.Offset < offset+int64(len(chunk)) || status.Result != nil && status.Result.StorageID != storageID) {
		return media.UploadStatus{}, ErrProtocol
	}
	return status, err
}

func requestUpload(client *http.Client, request *http.Request) (media.UploadStatus, error) {
	var status media.UploadStatus
	if err := requestJSON(client, request, &status, 4096); err != nil {
		return status, err
	}
	if !status.Valid() {
		return media.UploadStatus{}, ErrProtocol
	}
	return status, nil
}

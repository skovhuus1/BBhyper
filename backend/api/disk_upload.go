package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

func (s *Server) diskUpload(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authorize(w, r, "vms.create")
	if !ok {
		return
	}
	if !actor.Can("media.import") {
		writeError(w, 403, "permission_denied", "Media import access required.")
		return
	}
	host, id := r.PathValue("id"), r.PathValue("upload")
	format := r.Header.Get("Upload-Format")
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(actor.OrganizationID+"/"+actor.ID+"/"+host+"/"+id)))
	name := compute.DiskUploadName(key, format)
	invalid := func() { writeError(w, 400, "invalid_vm_import", "Invalid disk transfer.") }
	if !agent.ValidID(host) || !agent.ValidID(id) || name == "" {
		invalid()
		return
	}
	select {
	case s.isoUploadSlots <- struct{}{}:
		defer func() { <-s.isoUploadSlots }()
	default:
		writeError(w, 503, "host_busy", "Transfer limit reached.")
		return
	}
	send := func(ctx context.Context, offset int64, data []byte, action string) error {
		return s.inventory.WriteDiskUpload(ctx, actor, host, key, format, offset, data, action)
	}
	ctl := http.NewResponseController(w)
	_ = ctl.SetReadDeadline(time.Now().Add(60 * time.Second))
	_ = ctl.SetWriteDeadline(time.Now().Add(90 * time.Second))
	if r.Method == "PUT" {
		offset, err := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
		if err != nil || offset < 0 || offset%compute.DiskUploadChunk != 0 || r.ContentLength < 1 || r.ContentLength > compute.DiskUploadChunk || offset > compute.DiskUploadLimit-r.ContentLength || r.Header.Get("Content-Type") != "application/octet-stream" {
			invalid()
			return
		}
		chunk, err := io.ReadAll(http.MaxBytesReader(w, r.Body, compute.DiskUploadChunk))
		if err != nil || int64(len(chunk)) != r.ContentLength {
			invalid()
			return
		}
		if err = send(r.Context(), offset, chunk, "append"); err != nil {
			replyVMImportError(w, err)
			return
		}
		writeJSON(w, 200, map[string]int64{"offset": offset + r.ContentLength})
		return
	}
	var in struct {
		Action string `json:"action"`
		Size   int64  `json:"size"`
		URL    string `json:"url"`
	}
	if !decodeBody(w, r, &in, 8192) {
		return
	}
	switch in.Action {
	case "finish", "cancel":
		if in.URL != "" || in.Size < 0 || in.Size > compute.DiskUploadLimit || in.Action == "finish" && in.Size == 0 {
			invalid()
			return
		}
		if err := send(r.Context(), in.Size, nil, in.Action); err != nil {
			replyVMImportError(w, err)
			return
		}
		writeJSON(w, 200, map[string]string{"name": name})
	case "url":
		// Verify host ownership before fetching any external content.
		if !agent.ValidID(host) || in.Size != 0 || in.URL == "" {
			invalid()
			return
		}
		var allowed bool
		if err := s.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM host_connections WHERE id=$1 AND organization_id=$2 AND status='reachable' AND capabilities @> '{"vmDiskImport":true}')`, host, actor.OrganizationID).Scan(&allowed); err != nil || !allowed {
			writeError(w, 409, "vm_import_unavailable", "Destination unavailable.")
			return
		}
		fetchCtx, cancelFetch := context.WithCancel(r.Context())
		defer cancelFetch()
		source, err := media.OpenDiskURL(fetchCtx, in.URL)
		if err != nil {
			writeError(w, 400, "invalid_iso_source", "Could not fetch disk from public HTTPS.")
			return
		}
		defer source.Body.Close()
		if source.ContentLength > compute.DiskUploadLimit || source.ContentLength == 0 {
			invalid()
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("X-Accel-Buffering", "no")
		encoder := json.NewEncoder(w)
		progress := func(offset int64) error {
			_ = ctl.SetWriteDeadline(time.Now().Add(5 * time.Minute))
			if err := encoder.Encode(map[string]int64{"offset": offset, "size": source.ContentLength}); err != nil {
				return err
			}
			return ctl.Flush()
		}
		if err = progress(0); err != nil {
			return
		}
		idle := time.AfterFunc(4*time.Minute, cancelFetch)
		defer idle.Stop()
		if err = transferDisk(fetchCtx, source.Body, source.ContentLength, send, func(n int64) error {
			idle.Reset(4 * time.Minute)
			return progress(n)
		}); err != nil {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
			defer cancel()
			_ = send(ctx, 0, nil, "cancel")
			_ = encoder.Encode(map[string]string{"error": "vm_import_failed"})
			return
		}
		_ = encoder.Encode(map[string]string{"name": name})
	default:
		invalid()
	}
}

func transferDisk(ctx context.Context, source io.Reader, total int64, send func(context.Context, int64, []byte, string) error, progress func(int64) error) error {
	data := make([]byte, compute.DiskUploadChunk)
	var offset int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.ReadFull(source, data)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return err
		}
		if n > 0 {
			if offset+int64(n) > compute.DiskUploadLimit {
				return compute.ErrImportFormat
			}
			if e := send(ctx, offset, data[:n], "append"); e != nil {
				return e
			}
			offset += int64(n)
			if e := progress(offset); e != nil {
				return e
			}
		}
		if err != nil {
			break
		}
	}
	if offset == 0 || total >= 0 && offset != total {
		return io.ErrUnexpectedEOF
	}
	return send(ctx, offset, nil, "finish")
}

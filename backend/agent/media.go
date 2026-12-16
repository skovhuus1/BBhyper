package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"virtualization-platform/backend/media"
)

func isoHandler(agentID string, importer *media.Downloader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-BBHyper-Agent-ID") != agentID {
			writeVM(w, http.StatusConflict, VMError{"host_identity"})
			return
		}
		contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || contentType != "application/json" {
			writeVM(w, http.StatusBadRequest, media.Error{Code: "invalid_iso"})
			return
		}
		body := http.MaxBytesReader(w, r.Body, 24*1024)
		defer body.Close()
		var input media.Request
		decoder := json.NewDecoder(body)
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || !ValidID(r.PathValue("id")) {
			writeVM(w, http.StatusBadRequest, media.Error{Code: "invalid_iso"})
			return
		}
		streamISOResult(w, r, func(ctx context.Context, report func(media.Progress) error) (media.Result, error) {
			return importer.Download(ctx, r.PathValue("id"), input, report)
		})
	}
}

func streamISOResult(w http.ResponseWriter, r *http.Request,
	perform func(context.Context, func(media.Progress) error) (media.Result, error),
) {
	controller := http.NewResponseController(w)
	w.Header().Set("Content-Type", "application/x-ndjson")
	encoder := json.NewEncoder(w)
	send := func(event media.Event) error {
		if err := controller.SetWriteDeadline(time.Now().Add(8 * time.Second)); err != nil {
			return err
		}
		defer controller.SetWriteDeadline(time.Time{})
		if err := encoder.Encode(event); err != nil {
			return err
		}
		return controller.Flush()
	}
	if controller.SetWriteDeadline(time.Now().Add(8*time.Second)) != nil || controller.Flush() != nil ||
		controller.SetWriteDeadline(time.Time{}) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Hour)
	defer cancel()
	result, err := perform(ctx, func(progress media.Progress) error { return send(media.Event{Progress: &progress}) })
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		var failure media.Error
		if !errors.As(err, &failure) {
			failure = media.Error{Code: "iso_transfer_interrupted"}
		}
		_ = send(media.Event{Error: &failure})
		return
	}
	_ = send(media.Event{Result: &result})
}

func (c *Client) DownloadISO(ctx context.Context, agentID, id string, input media.Request, report func(media.Progress) error) (media.Result, error) {
	if !ValidID(agentID) || !ValidID(id) {
		return media.Result{}, media.Error{Code: "invalid_iso"}
	}
	request, err := c.operationRequest(ctx, agentID, "/v1/isos/"+id, input)
	if err != nil {
		return media.Result{}, err
	}
	return c.requestISOStream(request, input, report)
}

func (c *Client) requestISOStream(request *http.Request, input media.Request, report func(media.Progress) error) (media.Result, error) {
	request.Header.Set("Accept", "application/x-ndjson")
	stream := *c.client
	stream.Timeout = 0
	response, err := serviceRequest(&stream, request)
	if err != nil {
		return media.Result{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		var failure media.Error
		if json.NewDecoder(http.MaxBytesReader(nil, response.Body, 8192)).Decode(&failure) == nil && failure.Code != "" {
			return media.Result{}, failure
		}
		return media.Result{}, &HTTPError{Status: response.StatusCode}
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 8192), 8192)
	for scanner.Scan() {
		var event media.Event
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			return media.Result{}, ErrProtocol
		}
		switch {
		case event.Error != nil:
			return media.Result{}, *event.Error
		case event.Result != nil:
			if event.Result.Name != input.Name || event.Result.Bytes <= 0 || event.Result.StorageID != input.StorageID ||
				!event.Result.MatchesChecksums(input.SHA256, input.SHA512) || !event.Result.MatchesPublisher(input.Signature) {
				return media.Result{}, ErrProtocol
			}
			if (input.Temporary && event.Result.Policy != media.Temporary && event.Result.Policy != media.Permanent) ||
				(!input.Temporary && event.Result.Policy != "" && event.Result.Policy != media.Permanent) ||
				(event.Result.CacheID != "" && (event.Result.Policy != media.Temporary || !ValidID(event.Result.CacheID))) {
				return media.Result{}, ErrProtocol
			}
			return *event.Result, nil
		case event.Progress != nil:
			p := *event.Progress
			if p.Bytes < 0 || p.Total < 0 || p.BytesPerSecond < 0 || (p.Total != 0 && p.Bytes > p.Total) {
				return media.Result{}, ErrProtocol
			}
			if err := report(p); err != nil {
				return media.Result{}, err
			}
		default:
			return media.Result{}, ErrProtocol
		}
	}
	if err := scanner.Err(); err != nil {
		return media.Result{}, err
	}
	return media.Result{}, io.ErrUnexpectedEOF
}

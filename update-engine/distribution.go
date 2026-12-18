package update

import (
	"crypto/ed25519"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Each channel points to a complete, verified cache directory. Switching
// this small pointer atomically preserves concurrent readers and restarts.
type publishedRelease struct {
	ID    string
	Notes string
}

func currentRelease(dir, channel string, keys []ed25519.PublicKey) (signedUpdate, string, error) {
	data, err := os.ReadFile(filepath.Join(dir, channel+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return signedUpdate{}, "", nil
	}
	var pointer publishedRelease
	if err != nil || json.Unmarshal(data, &pointer) != nil || !ValidID(pointer.ID) {
		return signedUpdate{}, "", ErrDeliverySource
	}
	root, err := os.OpenRoot(filepath.Join(dir, pointer.ID))
	if err != nil {
		return signedUpdate{}, "", err
	}
	defer root.Close()
	signed, err := readSignedUpdate(root, keys)
	if err != nil || signed.id() != pointer.ID || signed.manifest.Channel != channel {
		return signedUpdate{}, "", ErrDeliverySource
	}
	return signed, pointer.Notes, nil
}

func publishRelease(dir, channel string, pointer publishedRelease) error {
	temp, err := os.CreateTemp(dir, ".publish-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	err = json.NewEncoder(temp).Encode(pointer)
	if err == nil {
		err = temp.Sync()
	}
	if e := temp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(temp.Name(), filepath.Join(dir, channel+".json")); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return syncDirectory(root)
}

// An independent, domain-separated authorization binds public notes to the
// manifest ID. Possession of an old signed package alone cannot publish it.
func releaseNotes(src io.Reader, id, channel, seed string, keys []ed25519.PublicKey) (string, int64, error) {
	var header [4]byte
	if _, err := io.ReadFull(src, header[:]); err != nil {
		return "", 0, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 && id == seed {
		return "", 4, nil
	}
	if size < ed25519.SignatureSize || size > 64<<10 {
		return "", 0, ErrDeliveryRejected
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(src, data); err != nil {
		return "", 0, err
	}
	notes := string(data[ed25519.SignatureSize:])
	for _, key := range keys {
		if len(key) == ed25519.PublicKeySize && ed25519.Verify(key, []byte("BBHyper distribution v1\n"+channel+"\n"+id+"\n"+notes), data[:ed25519.SignatureSize]) {
			return notes, int64(size) + 4, nil
		}
	}
	return "", 0, ErrDeliveryRejected
}

func DistributionAPI(dir string, keys []ed25519.PublicKey, seed string) http.Handler {
	mux := http.NewServeMux()
	writer := make(chan struct{}, 1)
	mux.HandleFunc("PUT "+feedPath+"{channel}/packages/{id}", func(w http.ResponseWriter, r *http.Request) {
		channel, id := r.PathValue("channel"), r.PathValue("id")
		if !ValidChannel(channel) || !ValidID(id) || r.ContentLength < 5 || r.ContentLength > MaxDeliveryBytes+(64<<10)+4 || r.Header.Get("Content-Type") != DeliveryMediaType {
			w.WriteHeader(400)
			return
		}
		ctl := http.NewResponseController(w)
		_ = ctl.SetReadDeadline(time.Now().Add(10 * time.Second))
		notes, prefix, err := releaseNotes(r.Body, id, channel, seed, keys)
		if err != nil {
			w.WriteHeader(403)
			return
		}
		_ = ctl.SetReadDeadline(time.Now().Add(60 * time.Minute))
		select {
		case writer <- struct{}{}:
			defer func() { <-writer }()
		default:
			w.WriteHeader(503)
			return
		}
		active, _, err := currentRelease(dir, channel, keys)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		if active.payload != nil && active.id() == id {
			w.WriteHeader(200)
			return
		}
		_, err = receiveDelivery(r.Context(), r.Body, r.ContentLength-prefix, dir, id, keys, func(m Manifest) error {
			if m.Channel != channel || active.payload != nil && VersionAtLeast(active.manifest.Version, m.Version) {
				return ErrDeliveryRejected
			}
			return nil
		})
		if err != nil {
			w.WriteHeader(422)
			return
		}
		if publishRelease(dir, channel, publishedRelease{id, notes}) != nil {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(201)
	})
	serve := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		channel, id := r.PathValue("channel"), r.PathValue("id")
		if !ValidChannel(channel) || r.URL.RawQuery != "" || id != "" && !ValidID(id) {
			w.WriteHeader(404)
			return
		}
		signed, notes, err := currentRelease(dir, channel, keys)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		if id == "" {
			if signed.payload == nil {
				w.WriteHeader(204)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(announcement{signed.payload, signed.signature, notes})
			return
		}
		if signed.payload == nil || signed.id() != id {
			w.WriteHeader(409)
			return
		}
		pkg, err := os.Open(filepath.Join(dir, id, Package))
		if err != nil {
			w.WriteHeader(500)
			return
		}
		defer pkg.Close()
		size := signed.packageAsset().Size
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		if r.Method != "HEAD" {
			_, _ = io.CopyN(w, pkg, size)
		}
	}
	mux.HandleFunc("GET "+feedPath+"{channel}/latest", serve)
	mux.HandleFunc("GET "+feedPath+"{channel}/packages/{id}", serve)
	return mux
}

package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

func TestISOPeerTransferResumesAndReleasesOnlyTheCopiedMedia(t *testing.T) {
	_, _, controller := startTestAgent(t, http.NotFoundHandler())
	authority := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: controller.Certificate[0]})
	base, err := ServerTLS(authority)
	if err != nil {
		t.Fatal(err)
	}
	source, err := NewISOPeer(base.ClientCAs)
	if err != nil {
		t.Fatal(err)
	}
	target, err := NewISOPeer(base.ClientCAs)
	if err != nil {
		t.Fatal(err)
	}
	const name = "peer-installer.iso"
	image := make([]byte, 5*1024*1024+2048)
	copy(image[16*2048+1:], "CD001")
	image[len(image)-1] = 'Z'
	digest := fmt.Sprintf("%x", sha256.Sum256(image))
	sourcePath := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(sourcePath, image, 0644); err != nil {
		t.Fatal(err)
	}
	reference := compute.ExternalISO{Store: "fixture", Path: name, Revision: strings.Repeat("d", 64)}
	source.open = func(got compute.ExternalISO) (*os.File, error) {
		if got != reference {
			return nil, compute.ErrISORevision
		}
		return os.Open(sourcePath)
	}
	source.fingerprint = func(_ context.Context, got compute.ExternalISO) (string, int64, error) {
		if got != reference {
			return "", 0, compute.ErrISORevision
		}
		return digest, int64(len(image)), nil
	}
	var breakFirstPull, resumed atomic.Bool
	storage := t.TempDir()
	cache := media.NewDownloader(storage)
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{22}, 32))
	start := func(peer *ISOPeer, id string, destination bool) (*Client, string) {
		importer := media.NewDownloader(t.TempDir())
		if destination {
			importer = cache
		}
		handler, err := Handler(token, id, func(context.Context) (Snapshot, error) {
			return Snapshot{Protocol: ProtocolVersion, AgentID: id, Hostname: "fixture", Version: "ci", Kernel: "6.12",
				Capabilities: Capabilities{ISOLibrary: true, ISOPeer: true},
				Resources:    []Resource{{Kind: "host", ExternalID: id, Name: "Fixture", Node: "fixture", Status: "online"}}}, nil
		}, nil, importer, nil, nil, nil, nil, nil, NativeOperations{ISOPeer: peer})
		if err != nil {
			t.Fatal(err)
		}
		secured := peer.Handler(handler)
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !destination && strings.HasPrefix(r.URL.Path, isoPeerPath) {
				if breakFirstPull.CompareAndSwap(true, false) {
					secured.ServeHTTP(&brokenISOResponse{ResponseWriter: w, remaining: 512 * 1024}, r)
					return
				}
				if r.Header.Get("Range") == "bytes=524288-" {
					resumed.Store(true)
				}
			}
			secured.ServeHTTP(w, r)
		}))
		server.TLS = peer.TLS(base)
		server.StartTLS()
		t.Cleanup(server.Close)
		trust := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
		client, err := NewClient(server.URL, token, trust, controller)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(client.Close)
		return client, trust
	}
	ctx := t.Context()
	sourceID, targetID, id := compute.NewID(), compute.NewID(), compute.NewID()
	provider, sourceTrust := start(source, sourceID, false)
	destination, _ := start(target, targetID, true)
	if _, err := provider.Inventory(ctx); err != nil {
		t.Fatalf("management mTLS changed: %v", err)
	}
	withoutIdentity, err := NewClient(provider.endpoint, token, sourceTrust, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer withoutIdentity.Close()
	if _, err := withoutIdentity.Inventory(ctx); err == nil {
		t.Fatal("an agent token bypassed client certificate authentication")
	}
	identity, err := destination.ISODestinationIdentity(ctx, targetID, id)
	if err != nil || identity.SHA256 != target.pin {
		t.Fatalf("destination identity: %+v %v", identity, err)
	}
	input := ISOOfferRequest{Source: reference, Destination: identity.SHA256}
	offer, err := provider.OfferISO(ctx, sourceID, id, input)
	if err != nil || offer.SHA256 != digest || offer.Bytes != int64(len(image)) {
		t.Fatalf("source offer: %s %d bytes: %v", offer.SHA256, offer.Bytes, err)
	}
	assertStatus := func(client *http.Client, path string, status int) {
		t.Helper()
		response, err := client.Get(provider.endpoint + path)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != status {
			t.Fatalf("%s: wanted %d, got %d", path, status, response.StatusCode)
		}
		_, _ = io.Copy(io.Discard, response.Body)
	}
	peerWithManagementToken, err := target.peerHTTPClient(sourceTrust, token)
	if err != nil {
		t.Fatal(err)
	}
	defer peerWithManagementToken.CloseIdleConnections()
	assertStatus(peerWithManagementToken, "/v1/inventory", http.StatusForbidden)
	assertStatus(peerWithManagementToken, isoPeerPath+id, http.StatusNotFound)
	unauthorizedPeer, err := NewISOPeer(base.ClientCAs)
	if err != nil {
		t.Fatal(err)
	}
	withTransferToken, err := unauthorizedPeer.peerHTTPClient(sourceTrust, offer.Token)
	if err != nil {
		t.Fatal(err)
	}
	defer withTransferToken.CloseIdleConnections()
	if response, err := withTransferToken.Get(provider.endpoint + isoPeerPath + id); err == nil {
		response.Body.Close()
		t.Fatal("an unregistered destination certificate passed transfer authentication")
	}

	progress := func(media.Progress) error { return nil }
	breakFirstPull.Store(true)
	if _, err := destination.PullISO(ctx, targetID, id, provider.ISOPeerPullFrom(name, offer), progress); !errors.Is(err, media.Error{Code: "iso_transfer_interrupted"}) {
		t.Fatalf("expected the broken peer stream to fail: %v", err)
	}
	if err := provider.RevokeISO(ctx, sourceID, id, offer.Token); err != nil {
		t.Fatal(err)
	}
	offer, err = provider.OfferISO(ctx, sourceID, id, input)
	if err != nil {
		t.Fatal(err)
	}
	copy, err := destination.PullISO(ctx, targetID, id, provider.ISOPeerPullFrom(name, offer), progress)
	if err != nil || !resumed.Load() || !copy.Verified || copy.Policy != media.Temporary || copy.CacheID == "" {
		t.Fatalf("resumed copy: %+v resumed=%t err=%v", copy, resumed.Load(), err)
	}
	if err := provider.RevokeISO(ctx, sourceID, id, offer.Token); err != nil {
		t.Fatal(err)
	}
	ref := media.CacheReference{ID: copy.CacheID, SHA256: digest}
	cachePath := filepath.Join(storage, compute.MediaCacheName, digest+".iso")
	data, err := os.ReadFile(cachePath)
	if err != nil || !bytes.Equal(data, image) || !ref.Matches(cachePath) {
		t.Fatalf("invalid copy in destination cache: %v", err)
	}
	vmID := compute.NewID()
	machine := compute.Definition{ID: vmID, ISO: name, ISOSHA256: digest, ISOTemporary: true, ISOCacheID: ref.ID}
	release := func() (media.CacheDisposition, error) {
		return cache.CleanupCache(ctx, ref, func() (media.CacheDisposition, error) {
			return cacheReferences([]compute.Definition{machine}, vmID, ref), nil
		})
	}
	if state, err := release(); err != nil || state != media.CacheInUse {
		t.Fatalf("released a cache file still attached to a VM: %s %v", state, err)
	}
	machine.FinishedInstallation, machine.FinishedCacheID = machine.AttachedISO(), ref.ID
	machine.ISOTemporary, machine.ISO, machine.ISOSHA256, machine.ISOCacheID = false, "", "", ""
	if state, err := release(); err != nil || state != media.CacheRemoved {
		t.Fatalf("could not release the finished copy: %s %v", state, err)
	}
	if _, err := os.Stat(cachePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("copied ISO still exists: %v", err)
	}
	data, err = os.ReadFile(sourcePath)
	if err != nil || !bytes.Equal(data, image) {
		t.Fatalf("original ISO changed after copy and cleanup: %v", err)
	}
}

type brokenISOResponse struct {
	http.ResponseWriter
	remaining int
}

func (w *brokenISOResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *brokenISOResponse) Write(data []byte) (int, error) {
	count := min(w.remaining, len(data))
	n, err := w.ResponseWriter.Write(data[:count])
	w.remaining -= n
	if w.remaining == 0 {
		_ = http.NewResponseController(w).Flush()
		panic(http.ErrAbortHandler)
	}
	return n, err
}

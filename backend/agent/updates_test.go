package agent

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"virtualization-platform/update-engine"
)

func TestUpdateDeliveryMutualTLS(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("node update packages target amd64")
	}
	const id = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	const otherID = "7befbab0-27eb-4101-837f-6c2b97a8a103"
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{26}, 32))
	keys, cache, staged := deliveryTestCache(t)
	node := filepath.Join(t.TempDir(), "node-cache")
	receiver, err := NewUpdateReceiver(node, "0.1.0", "stable", keys)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := Handler(token, id, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{UpdateReceiver: receiver})
	if err != nil {
		t.Fatal(err)
	}
	var transfers atomic.Int32
	server, trust, identity := startTestAgent(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			transfers.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	deliver := func(token, agentID string, useIdentity bool) (update.StagedUpdate, error) {
		t.Helper()
		auth := identity
		if !useIdentity {
			auth = nil
		}
		client, err := NewClient(server.URL, token, trust, auth)
		if err != nil {
			return update.StagedUpdate{}, err
		}
		defer client.Close()
		body, err := update.OpenCachedDelivery(t.Context(), cache, staged.ID, "stable", keys)
		if err != nil {
			return update.StagedUpdate{}, err
		}
		defer body.Close()
		return client.DeliverUpdate(t.Context(), agentID, body)
	}
	if _, err := deliver(token, id, false); err == nil {
		t.Fatal("an agent token alone was accepted")
	}
	wrong := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{27}, 32))
	var httpErr *HTTPError
	if _, err := deliver(wrong, id, true); !errors.As(err, &httpErr) || httpErr.Status != http.StatusUnauthorized {
		t.Fatalf("expected wrong-token failure, got %v", err)
	}
	var failure VMError
	if _, err := deliver(token, otherID, true); !errors.As(err, &failure) || failure.Code != "host_identity" {
		t.Fatalf("expected wrong-destination failure, got %v", err)
	}
	for i := range 2 {
		result, err := deliver(token, id, true)
		if err != nil || result.ID != staged.ID || result.Reused != (i == 1) {
			t.Fatalf("delivery %d returned %+v, %v", i, result, err)
		}
	}
	if transfers.Load() != 1 {
		t.Fatalf("expected one transfer after two verified deliveries, got %d", transfers.Load())
	}
	packageFile := filepath.Join(node, staged.ID, update.Package)
	data, err := os.ReadFile(packageFile)
	if err != nil || string(data) != "test bytes from the management cache" {
		t.Fatalf("node did not persist the verified cache file: %q, %v", data, err)
	}
	data[0] ^= 1
	if err := os.WriteFile(packageFile, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := deliver(token, id, true); !errors.As(err, &failure) || failure.Code != "update_delivery_rejected" || transfers.Load() != 1 {
		t.Fatalf("a tampered cache entry was accepted or overwritten: %v", err)
	}
}

func deliveryTestCache(t *testing.T) ([]ed25519.PublicKey, string, update.StagedUpdate) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	source, err := os.OpenRoot(t.TempDir())
	must(err)
	defer source.Close()
	for _, name := range []string{update.Image, update.Package, update.SBOM} {
		must(source.WriteFile(name, []byte("test bytes from the management cache"), 0600))
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	defer clear(private)
	manifest, err := update.CreateManifest(source, "0.1.1", "stable", strings.Repeat("a", 40))
	must(err)
	data, err := json.Marshal(manifest)
	must(err)
	must(source.WriteFile(update.ManifestFile, data, 0600))
	must(source.WriteFile(update.SignatureFile, []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(private, data))), 0600))
	keys := []ed25519.PublicKey{public}
	cache := filepath.Join(t.TempDir(), "management-cache")
	staged, err := update.Stage(t.Context(), source, cache, update.Policy{InstalledVersion: "0.1.0"}, keys)
	must(err)
	return keys, cache, staged
}

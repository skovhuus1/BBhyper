package update

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestManagementDistribution(t *testing.T) {
	_, key, files := gitHubReleaseFixture(t, "1.2.0-dev.2", "development", 10)
	signer, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keys := []ed25519.PublicKey{key, signer}
	dir := t.TempDir()
	api := DistributionAPI(dir, keys, "")
	id := fmt.Sprintf("%x", sha256.Sum256(files[10]))
	signature := ed25519.Sign(private, []byte("BBHyper distribution v1\ndevelopment\n"+id+"\nRelease notes"))
	body := bytes.NewBuffer(nil)
	header := append(signature, []byte("Release notes")...)
	_ = binary.Write(body, binary.BigEndian, uint32(len(header)))
	body.Write(header)
	_ = binary.Write(body, binary.BigEndian, uint32(len(files[10])))
	_ = binary.Write(body, binary.BigEndian, uint16(len(files[11])))
	body.Write(files[10])
	body.Write(files[11])
	body.Write(files[12])
	put := func(want int) {
		r := httptest.NewRequest("PUT", feedPath+"development/packages/"+id, bytes.NewReader(body.Bytes()))
		r.Header.Set("Content-Type", DeliveryMediaType)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("publish %d want %d", w.Code, want)
		}
	}
	body.Bytes()[4] ^= 1
	put(403)
	body.Bytes()[4] ^= 1
	body.Bytes()[body.Len()-1] ^= 1
	put(422)
	body.Bytes()[body.Len()-1] ^= 1
	put(201)
	api = DistributionAPI(dir, keys, "")
	put(200)
	var corrupt atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("customer needed credentials")
		}
		if corrupt.Load() {
			_, _ = w.Write(make([]byte, len(files[12])))
			return
		}
		api.ServeHTTP(w, r)
	}))
	defer server.Close()
	client, err := NewManagementFeed(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.client.Transport = server.Client().Transport
	policy := Policy{InstalledVersion: "1.2.0-dev.1", Channel: "development"}
	ctx := t.Context()
	candidate, err := client.Check(ctx, policy, keys)
	if err != nil || candidate == nil || candidate.Notes != "Release notes" {
		t.Fatal(candidate, err)
	}
	if _, err = client.Check(ctx, policy, []ed25519.PublicKey{make([]byte, 32)}); err == nil {
		t.Fatal("untrusted key accepted")
	}
	if next, err := client.Check(ctx, Policy{InstalledVersion: "1.2.0-dev.2", Channel: "development"}, keys); err != nil || next != nil {
		t.Fatal("same version offered")
	}
	cache := filepath.Join(t.TempDir(), "cache")
	if _, err = client.Fetch(ctx, cache, policy, keys, strings.Repeat("b", 64)); !errors.Is(err, ErrReleaseChanged) {
		t.Fatal(err)
	}
	corrupt.Store(true)
	if _, err = client.Fetch(ctx, cache, policy, keys, candidate.ID); err == nil {
		t.Fatal("bad package accepted")
	}
	corrupt.Store(false)
	if staged, err := client.Fetch(ctx, cache, policy, keys, candidate.ID); err != nil || staged == nil || staged.ID != candidate.ID {
		t.Fatal(err)
	}
	for _, path := range []string{"unknown/latest", "development/latest?url=https://example.org", "development/packages/123", "development/packages/" + strings.Repeat("c", 64)} {
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequest("GET", feedPath+path, nil))
		if w.Code < 400 {
			t.Fatal(path)
		}
	}
	for _, bad := range []string{"http://example.org", "https://u@example.org", "https://example.org/other", "https://example.org?q=x"} {
		if _, err := NewManagementFeed(bad); err == nil {
			t.Fatal(bad)
		}
	}
}

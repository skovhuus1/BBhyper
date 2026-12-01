package update

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBootstrapDeliveryVerifiesBeforePublishing(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("node packages target amd64")
	}
	source, key, _ := signedFixture(t, "1.2.0", "stable")
	keys := []ed25519.PublicKey{key}
	cache := filepath.Join(t.TempDir(), "management")
	staged, err := Stage(t.Context(), source, cache, Policy{InstalledVersion: "1.1.0"}, keys)
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := OpenCachedDelivery(t.Context(), cache, staged.ID, "stable", keys)
	if err != nil {
		t.Fatal(err)
	}
	defer delivery.Close()
	data, err := io.ReadAll(delivery)
	if err != nil {
		t.Fatal(err)
	}
	node := filepath.Join(t.TempDir(), "bootstrap")
	for _, transfer := range []struct {
		name    string
		channel string
		body    []byte
	}{
		{"wrong channel", "beta", data},
		{"truncated transfer", "stable", data[:len(data)-1]},
	} {
		t.Run(transfer.name, func(t *testing.T) {
			if _, err := ReceiveBootstrap(t.Context(), bytes.NewReader(transfer.body), delivery.Size, node, staged.ID, transfer.channel, keys); err == nil {
				t.Fatal("an ineligible transfer reached the cache")
			}
			if entries, err := os.ReadDir(node); (!errors.Is(err, os.ErrNotExist) && err != nil) || len(entries) != 0 {
				t.Fatalf("rejected transfer left cache entries: %v, %v", entries, err)
			}
		})
	}
	result, err := ReceiveBootstrap(t.Context(), bytes.NewReader(data), delivery.Size, node, staged.ID, "stable", keys)
	if err != nil || result.Reused || result.ID != staged.ID {
		t.Fatalf("fresh bootstrap receipt %+v, %v", result, err)
	}
	result, err = CachedBootstrapStatus(t.Context(), node, staged.ID, "stable", keys)
	if err != nil || !result.Reused || result.ID != staged.ID {
		t.Fatalf("cached bootstrap receipt %+v, %v", result, err)
	}
	if err := os.WriteFile(filepath.Join(node, staged.ID, Package), []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := CachedBootstrapStatus(t.Context(), node, staged.ID, "stable", keys); err == nil {
		t.Fatal("cached bootstrap accepted changed bytes")
	}
}

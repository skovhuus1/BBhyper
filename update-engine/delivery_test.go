package update

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestReceiveDelivery(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("node update packages target amd64")
	}
	source, key, _ := signedFixture(t, "1.2.0", "stable")
	keys := []ed25519.PublicKey{key}
	policy := Policy{InstalledVersion: "1.1.0"}
	cache := filepath.Join(t.TempDir(), "management")
	staged, err := Stage(t.Context(), source, cache, policy, keys)
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := OpenCachedDelivery(t.Context(), cache, staged.ID, "stable", keys)
	if err != nil {
		t.Fatal(err)
	}
	defer delivery.Close()
	data, err := io.ReadAll(delivery)
	if err != nil || int64(len(data)) != delivery.Size {
		t.Fatalf("invalid wire size: %d / %d, %v", len(data), delivery.Size, err)
	}
	node := filepath.Join(t.TempDir(), "node")
	if _, err := CachedDeliveryStatus(t.Context(), node, delivery.ID, policy, keys); !errors.Is(err, ErrDeliveryMissing) {
		t.Fatalf("empty node returned %v", err)
	}
	other, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		data   []byte
		length int64
		id     string
		policy Policy
		keys   []ed25519.PublicKey
		want   string
	}{
		{"wrong key", data, delivery.Size, delivery.ID, policy, []ed25519.PublicKey{other}, "trusted key"},
		{"wrong ID", data, delivery.Size, strings.Repeat("a", 64), policy, keys, "rejected"},
		{"wrong channel", data, delivery.Size, delivery.ID, Policy{InstalledVersion: "1.1.0", Channel: "beta"}, keys, "outside"},
		{"downgrade", data, delivery.Size, delivery.ID, Policy{InstalledVersion: "1.3.0"}, keys, "newer"},
		{"corrupt byte", append(bytes.Clone(data[:len(data)-1]), 0), delivery.Size, delivery.ID, policy, keys, "differs"},
		{"truncated", data[:len(data)-1], delivery.Size, delivery.ID, policy, keys, "differs"},
		{"trailing byte", append(bytes.Clone(data), 0), delivery.Size, delivery.ID, policy, keys, "exceeds"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := ReceiveDelivery(t.Context(), bytes.NewReader(test.data), test.length, node, test.id, test.policy, test.keys)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("want %q, got %v", test.want, err)
			}
			if entries, err := os.ReadDir(node); (!errors.Is(err, os.ErrNotExist) && err != nil) || len(entries) != 0 {
				t.Fatalf("invalid transfer left a cache entry: %v, %v", entries, err)
			}
		})
	}
	received, err := ReceiveDelivery(t.Context(), bytes.NewReader(data), delivery.Size, node, delivery.ID, policy, keys)
	if err != nil || received.Reused || received.ID != delivery.ID {
		t.Fatalf("unexpected result: %+v, %v", received, err)
	}
	reused, err := CachedDeliveryStatus(t.Context(), node, delivery.ID, policy, keys)
	if err != nil || !reused.Reused || reused.ID != delivery.ID {
		t.Fatalf("unexpected receipt: %+v, %v", reused, err)
	}
	if err := os.WriteFile(filepath.Join(cache, staged.ID, Package), []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenCachedDelivery(t.Context(), cache, delivery.ID, "stable", keys); err == nil {
		t.Fatal("an altered management package was delivered")
	}
}

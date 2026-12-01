package update

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestGitHubFetchISO(t *testing.T) {
	for _, mode := range []string{"complete", "split", "missing", "altered", "draft"} {
		t.Run(mode, func(t *testing.T) {
			release, key, files := gitHubReleaseFixture(t, "1.2.0", "stable", 10)
			release.ID = 17
			release.Draft = mode == "draft"
			image := []byte("fixture-" + Image)
			name := Image + ".part0001"
			if mode == "complete" {
				name = Image
			}
			assets := release.Assets
			if mode != "missing" {
				assets = append(assets, gitHubReleaseAsset{ID: 13, Name: name, State: "uploaded", Size: int64(len(image))})
			}
			files[13] = image
			if mode == "altered" {
				files[13] = append([]byte("X"), image[1:]...)
			}
			release.Assets = nil
			var transfers atomic.Int32
			client := gitHubFixture(t, "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/example/BBHyper/releases/tags/v1.2.0":
					_ = json.NewEncoder(w).Encode(release)
				case "/repos/example/BBHyper/releases/17/assets":
					if r.URL.Query().Get("page") == "1" {
						w.Header().Set("Link", `<https://api.github.com/repos/example/BBHyper/releases/17/assets?page=2>; rel="next"`)
						_ = json.NewEncoder(w).Encode(assets[:2])
					} else {
						_ = json.NewEncoder(w).Encode(assets[2:])
					}
				case "/repos/example/BBHyper/releases/assets/13":
					transfers.Add(1)
					writeGitHubAsset(t, w, r, files)
				default:
					writeGitHubAsset(t, w, r, files)
				}
			}))
			output := filepath.Join(t.TempDir(), "output")
			result, err := client.FetchISO(t.Context(), release.Tag, output, []ed25519.PublicKey{key})
			if mode == "complete" || mode == "split" {
				if err != nil || result.Version != "1.2.0" {
					t.Fatalf("verified ISO download failed: %v", err)
				}
				data, err := os.ReadFile(filepath.Join(output, Image))
				if err != nil || string(data) != string(image) {
					t.Fatalf("verified ISO was not published: %v", err)
				}
				if _, err := client.FetchISO(t.Context(), release.Tag, output, []ed25519.PublicKey{key}); err != nil || transfers.Load() != 1 {
					t.Fatalf("a verified existing ISO was not reused: %v", err)
				}
			} else {
				if err == nil {
					t.Fatal("invalid source was accepted")
				}
				if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("invalid source published an ISO: %v", err)
				}
				if mode != "altered" && transfers.Load() != 0 {
					t.Fatal("an incomplete or draft release started the image download")
				}
			}
		})
	}
}

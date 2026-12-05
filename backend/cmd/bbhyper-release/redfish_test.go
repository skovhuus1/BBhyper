package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	update "virtualization-platform/update-engine"
)

func TestBMCReleaseCommandUsesSignedISO(t *testing.T) {
	const (
		system = "/redfish/v1/Systems/Node"
		uuid   = "14e04c41-4d18-438e-a80a-86aba9c4a975"
		list   = system + "/VirtualMedia"
		slot   = list + "/CD"
		action = slot + "/Actions/VirtualMedia.InsertMedia"
		iso    = "installer media"
	)
	var mounted atomic.Bool
	var bootPatches atomic.Int32
	handler := http.NewServeMux()
	handler.HandleFunc("GET /BBHyper-amd64.iso", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the ISO request included BMC credentials")
		}
		fmt.Fprint(w, iso)
	})
	handler.HandleFunc("GET "+system, func(w http.ResponseWriter, r *http.Request) {
		enabled := "Disabled"
		tag := `"initial"`
		if bootPatches.Load() > 0 {
			enabled = "Once"
			tag = `"configured"`
		}
		w.Header().Set("ETag", tag)
		fmt.Fprintf(w, `{"@odata.id":%q,"UUID":%q,"SystemType":"Physical","PowerState":"Off","VirtualMedia":{"@odata.id":%q},
			"Boot":{"BootSourceOverrideEnabled":%q,"BootSourceOverrideTarget":"Cd",
				"BootSourceOverrideTarget@Redfish.AllowableValues":["Cd","Pxe"],"BootSourceOverrideMode":"UEFI"}}`, system, uuid, list, enabled)
	})
	handler.HandleFunc("GET "+list, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"@odata.id":%q,"Members":[{"@odata.id":%q}]}`, list, slot)
	})
	handler.HandleFunc("GET "+slot, func(w http.ResponseWriter, r *http.Request) {
		inserted, image := mounted.Load(), ""
		if inserted {
			image = "https://" + r.Host + "/" + update.Image
		}
		fmt.Fprintf(w, `{"@odata.id":%q,"MediaTypes":["DVD"],"Image":%q,"Inserted":%t,"WriteProtected":true,"Actions":{"#VirtualMedia.InsertMedia":{"target":%q}}}`,
			slot, image, inserted, action)
	})
	handler.HandleFunc("POST "+action, func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Image                    string
			Inserted, WriteProtected bool
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Image != "https://"+r.Host+"/"+update.Image ||
			!input.Inserted || !input.WriteProtected {
			t.Errorf("unexpected media request %+v, %v", input, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mounted.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	handler.HandleFunc("PATCH "+system, func(w http.ResponseWriter, r *http.Request) {
		var input map[string]map[string]string
		err := json.NewDecoder(r.Body).Decode(&input)
		boot := input["Boot"]
		if r.Header.Get("If-Match") != `"initial"` || !mounted.Load() || err != nil ||
			len(input) != 1 || len(boot) != 2 || boot["BootSourceOverrideEnabled"] != "Once" || boot["BootSourceOverrideTarget"] != "Cd" {
			t.Errorf("unexpected boot update %v, %v", input, err)
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		bootPatches.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	server := httptest.NewTLSServer(handler)
	defer server.Close()

	dir := t.TempDir()
	put := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, name := range []string{update.Image, update.Package, update.SBOM} {
		put(name, []byte(iso))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	manifest, err := update.CreateManifest(root, "0.1.0-dev.124", "development", strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	ca := put("server.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	auth := []string{"--origin", server.URL, "--bmc-ca", ca, "--system", system, "--uuid", uuid,
		"--username", "operator", "--password-file", put("password", []byte("secret\r\n"))}
	if err := run(append([]string{"inspect-bmc"}, auth...)); err != nil || mounted.Load() {
		t.Fatalf("read-only inspection returned %v, mounted = %t", err, mounted.Load())
	}
	stage := append([]string{"stage-bmc-media"}, auth...)
	stage = append(stage, "--iso-url", server.URL+"/"+update.Image, "--media-ca", ca,
		"--manifest", put(update.ManifestFile, body), "--public-key", put("release.pem", pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: key})),
		"--signature", put(update.SignatureFile, []byte(base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)))))
	if err := run(stage); err == nil || mounted.Load() {
		t.Fatalf("invalid signature returned %v, mounted = %t", err, mounted.Load())
	}
	put(update.SignatureFile, []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(private, body))))
	if err := run(stage); err != nil || !mounted.Load() {
		t.Fatalf("verified mount returned %v, mounted = %t", err, mounted.Load())
	}
	if bootPatches.Load() != 0 {
		t.Fatal("ordinary media staging changed the boot override")
	}
	for range 2 {
		if err := run(append(stage, "--boot-once")); err != nil || bootPatches.Load() != 1 {
			t.Fatalf("one-time boot returned %v, PATCH count = %d", err, bootPatches.Load())
		}
	}
}

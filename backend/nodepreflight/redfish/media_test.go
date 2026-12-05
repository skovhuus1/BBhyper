package redfish

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	update "virtualization-platform/update-engine"
)

const (
	system = "/redfish/v1/Systems/Node"
	uuid   = "14e04c41-4d18-438e-a80a-86aba9c4a975"
	media  = "https://images.example.test/v1/BBHyper-amd64.iso"
)

func TestAttachVerifiedRedfishMedia(t *testing.T) {
	for _, mode := range []string{"direct", "manager", "shared", "foreign", "power change", "occupied", "writable", "unconfirmed", "invalid action", "redirect", "wrong UUID"} {
		t.Run(mode, func(t *testing.T) {
			collection := system + "/VirtualMedia"
			manager := "/redfish/v1/Managers/Node"
			if mode == "manager" || mode == "shared" {
				collection = manager + "/VirtualMedia"
			}
			slot := collection + "/CD"
			action := slot + "/Actions/VirtualMedia.InsertMedia"
			var posts, hostReads, slotReads atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if user, pass, ok := r.BasicAuth(); !ok || user != "operator" || pass != "test-password" {
					t.Error("Redfish credentials missing or altered")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				var output any
				switch r.Method + " " + r.URL.Path {
				case "GET " + system:
					if mode == "redirect" {
						http.Redirect(w, r, "/attempted-cross-resource", http.StatusTemporaryRedirect)
						return
					}
					count := hostReads.Add(1)
					state := "Off"
					if mode == "power change" && count > 1 {
						state = "On"
					}
					host := map[string]any{"@odata.id": system, "UUID": strings.ToUpper(uuid), "SystemType": "Physical", "PowerState": state}
					switch mode {
					case "manager", "shared":
						host["Links"] = map[string][]reference{"ManagedBy": {{Path: manager}}}
					case "foreign":
						host["VirtualMedia"] = reference{Path: "/redfish/v1/Systems/Other/VirtualMedia"}
					default:
						host["VirtualMedia"] = reference{Path: collection}
					}
					output = host
				case "GET " + manager:
					systems := []reference{{Path: system}}
					if mode == "shared" {
						systems = append(systems, reference{Path: "/redfish/v1/Systems/Other"})
					}
					output = map[string]any{"@odata.id": manager, "VirtualMedia": reference{Path: collection},
						"Links": map[string][]reference{"ManagerForServers": systems}}
				case "GET " + collection:
					output = map[string]any{"@odata.id": collection, "Members": []reference{{Path: slot}}}
				case "GET " + slot:
					reads := slotReads.Add(1)
					image, inserted, protected := "", false, true
					if mode == "occupied" {
						image, inserted = "https://images.example.test/other.iso", true
					}
					if posts.Load() != 0 && reads > 2 && mode != "unconfirmed" {
						image, inserted, protected = media, true, mode != "writable"
					}
					target := action
					if mode == "invalid action" {
						target = system + "/Actions/ComputerSystem.Reset"
					}
					output = map[string]any{"@odata.id": slot, "MediaTypes": []string{"CD", "DVD"}, "Image": image, "Inserted": inserted,
						"WriteProtected": protected, "Actions": map[string]any{"#VirtualMedia.InsertMedia": map[string]string{"target": target}}}
				case "POST " + action:
					var body struct {
						Image                    string
						Inserted, WriteProtected bool
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Image != media || !body.Inserted || !body.WriteProtected {
						t.Errorf("unsafe InsertMedia body: %+v, %v", body, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					posts.Add(1)
					w.WriteHeader(http.StatusAccepted)
					return
				default:
					t.Errorf("unexpected Redfish request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if err := json.NewEncoder(w).Encode(output); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			client, err := New(server.URL, "operator", "test-password", trust(server))
			if err != nil {
				t.Fatal(err)
			}
			expected := uuid
			if mode == "wrong UUID" {
				expected = "033f54cb-fafb-4249-9b41-538edb154077"
			}
			ctx := t.Context()
			if mode == "unconfirmed" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 600*time.Millisecond)
				defer cancel()
			}
			attached, err := client.Attach(ctx, system, expected, slot, VerifiedISO{url: media})
			switch mode {
			case "direct", "manager":
				if err != nil || attached.Slot != slot || attached.AlreadyAttached || posts.Load() != 1 {
					t.Fatalf("attachment = %+v, error = %v, POST count = %d", attached, err, posts.Load())
				}
				again, err := client.Attach(t.Context(), system, uuid, "", VerifiedISO{url: media})
				if err != nil || !again.AlreadyAttached || posts.Load() != 1 {
					t.Fatalf("repeated attachment = %+v, error = %v, POST count = %d", again, err, posts.Load())
				}
			case "writable":
				if err == nil || !strings.Contains(err.Error(), "writable") || posts.Load() != 1 {
					t.Fatalf("expected one attempt and a writable-media error; got %v, %d", err, posts.Load())
				}
			case "unconfirmed":
				if err == nil || !strings.Contains(err.Error(), "unconfirmed") || posts.Load() != 1 {
					t.Fatalf("expected one attempt and an unconfirmed-media error; got %v, %d", err, posts.Load())
				}
			default:
				if err == nil || posts.Load() != 0 {
					t.Fatalf("expected rejection before POST; got %v, %d", err, posts.Load())
				}
			}
		})
	}
}

func TestVerifyISOBindsExactHTTPSBytesToSignature(t *testing.T) {
	const installer = "test ISO contents"
	body := []byte(installer)
	manifest := update.Manifest{Schema: 1, Product: "BBHyper", Version: "0.1.0-dev.124", Channel: "development",
		Architecture: "amd64", Debian: "trixie", Commit: strings.Repeat("a", 40)}
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	for _, name := range []string{update.Image, update.Package, update.SBOM} {
		manifest.Artifacts = append(manifest.Artifacts, update.Asset{Name: name, Size: int64(len(body)), SHA256: digest})
	}
	payload, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	key, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signature := ed25519.Sign(private, payload)
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "" {
			t.Error("the ISO origin received an Authorization header")
		}
		switch r.URL.Path {
		case "/good.iso":
			fmt.Fprint(w, installer)
		case "/bad.iso":
			fmt.Fprint(w, "BAD"+installer[3:])
		case "/redirect.iso":
			http.Redirect(w, r, "/good.iso", http.StatusFound)
		default:
			t.Errorf("unexpected ISO request: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	for _, path := range []string{"/good.iso", "/bad.iso", "/redirect.iso"} {
		image, err := VerifyISO(t.Context(), server.URL+path, trust(server), payload, signature, key)
		if path == "/good.iso" {
			if err != nil || image.url != server.URL+path || image.Version != manifest.Version || image.SHA256 != digest {
				t.Fatalf("verification = %+v, %v", image, err)
			}
		} else if err == nil {
			t.Fatalf("accepted %s", path)
		}
	}
	signature[0] ^= 1
	if _, err := VerifyISO(t.Context(), server.URL+"/good.iso", trust(server), payload, signature, key); err == nil {
		t.Fatal("accepted invalid manifest signature")
	}
	if requests.Load() != 3 {
		t.Fatalf("followed a redirect or fetched before verifying the signature: %d requests", requests.Load())
	}
}

func trust(server *httptest.Server) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
}

func TestRedfishInspectionRequiresTrustedTLS(t *testing.T) {
	one := httptest.NewTLSServer(http.NotFoundHandler())
	defer one.Close()
	two := httptest.NewUnstartedServer(http.NotFoundHandler())
	two.StartTLS()
	defer two.Close()
	// httptest's shared leaf is sufficient here to check that a redirected HTTP
	// origin or a URL with embedded credentials is rejected before connecting.
	for _, address := range []string{strings.Replace(one.URL, "https:", "http:", 1), one.URL + "/resource", one.URL + "?token=x",
		strings.Replace(two.URL, "https://", "https://user:password@", 1)} {
		if _, err := New(address, "operator", "secret", trust(one)); err == nil {
			t.Fatalf("accepted unsafe origin %q", address)
		}
	}
	client, err := New(one.URL, "operator", "secret", nil)
	if client != nil || err == nil {
		t.Fatal("client accepted connection without a BMC trust certificate")
	}
}

func TestOpticalBootPreservesCurrentSelection(t *testing.T) {
	host := computer{PowerState: "Off", ETag: `W/"state-1"`, Boot: bootOverride{Enabled: "Disabled", AllowedTargets: []string{"Cd"}}}
	if already, err := host.opticalBoot(); already || err != nil {
		t.Fatalf("available boot override reported already=%t, err=%v", already, err)
	}
	host.Boot.Enabled, host.Boot.Target = "Once", "Cd"
	if already, err := host.opticalBoot(); !already || err != nil {
		t.Fatalf("existing optical override reported already=%t, err=%v", already, err)
	}
	host.Boot.Target = "Pxe"
	if _, err := host.opticalBoot(); err == nil {
		t.Fatal("an existing PXE selection could be overwritten")
	}
	host.Boot.Enabled, host.ETag = "Disabled", "*"
	if _, err := host.opticalBoot(); err == nil {
		t.Fatal("an unconditional request could replace the current boot selection")
	}
	host.ETag, host.PowerState = `"a"`, "On"
	if _, err := host.opticalBoot(); err == nil {
		t.Fatal("an active system accepted a boot override")
	}
}

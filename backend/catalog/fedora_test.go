package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestFedoraDiscoversOnlyPinnedStableInstallerReleases(t *testing.T) {
	source := fedoraFixture(t)
	rows := fedora45Index()
	expired := rows[0]
	expired.Version, expired.Link = "43", strings.NewReplacer("/45/", "/43/", "-45-", "-43-").Replace(expired.Link)
	beta := rows[0]
	beta.Version = "45 Beta"
	unknown := rows[0]
	unknown.Version, unknown.Link = "99", strings.NewReplacer("/45/", "/99/", "-45-", "-99-").Replace(unknown.Link)
	future := rows[0]
	future.Version, future.Link = "47", strings.NewReplacer("/45/", "/47/", "-45-", "-47-").Replace(future.Link)
	rows = append(rows, expired, beta, unknown, future)
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	found, err := fedoraEntries(source, data, time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	if err != nil || len(found) != 4 || found[3].image.Version != "47" {
		t.Fatalf("unexpected stable installer candidates: %+v, %v", found, err)
	}
	rows[0].Link = strings.Replace(rows[0].Link, "download.fedoraproject.org", "example.test", 1)
	data, err = json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fedoraEntries(source, data, time.Now()); err == nil {
		t.Fatal("Fedora discovery could replace the approved project download location")
	}
}

func TestFedoraCatalogVerifiesPublisherChecksumAndSize(t *testing.T) {
	source := fedoraFixture(t)
	gpgv, err := exec.LookPath("gpgv")
	if err != nil {
		t.Skip("gpgv executable is required for Fedora signature tests")
	}
	server, err := os.ReadFile("testdata/fedora-45-server.checksum")
	if err != nil {
		t.Fatal(err)
	}
	workstation, err := os.ReadFile("testdata/fedora-45-workstation.checksum")
	if err != nil {
		t.Fatal(err)
	}
	rows := fedora45Index()
	makeService := func(index []fedoraRelease, checked []byte) *Service {
		service := &Service{definitions: []definition{source}, verifier: gpgv}
		service.client = &http.Client{Transport: fixtureTransport(func(request *http.Request) (*http.Response, error) {
			response := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}
			address := request.URL.String()
			if request.Method == http.MethodHead {
				for _, row := range index {
					if address == fedoraBase+strings.TrimPrefix(row.Link, fedoraPublished) {
						response.ContentLength, _ = row.Size.Int64()
						return response, nil
					}
				}
				response.StatusCode = http.StatusNotFound
				return response, nil
			}
			var body []byte
			switch address {
			case source.Index:
				var err error
				body, err = json.Marshal(index)
				if err != nil {
					return nil, err
				}
			case fedoraBase + "45/Server/x86_64/iso/Fedora-Server-45-1.4-x86_64-CHECKSUM":
				body = checked
			case fedoraBase + "45/Workstation/x86_64/iso/Fedora-Workstation-45-1.4-x86_64-CHECKSUM":
				body = workstation
			default:
				return nil, errors.New("unexpected Fedora metadata request")
			}
			response.Body = io.NopCloser(bytes.NewReader(body))
			return response, nil
		})}
		return service
	}
	service := makeService(rows, server)
	images, err := service.fetch(t.Context(), source)
	if err != nil || len(images) != 3 {
		t.Fatalf("unexpected verified Fedora catalog: %+v, %v", images, err)
	}
	for i, image := range images {
		size, err := rows[i].Size.Int64()
		if err != nil || image.SHA256 != rows[i].SHA256 || image.Bytes != size || !service.trusted(image) {
			t.Fatalf("invalid result for Fedora installer: %+v", image)
		}
	}
	changed := append([]fedoraRelease(nil), rows...)
	changed[0].SHA256 = strings.Repeat("f", 64)
	if _, err := makeService(changed, server).fetch(t.Context(), source); err == nil {
		t.Fatal("Fedora discovery with an altered checksum was accepted")
	}
	if _, err := makeService(rows, bytes.Replace(server, []byte("4100390912"), []byte("4100390913"), 1)).fetch(t.Context(), source); err == nil {
		t.Fatal("an altered signed Fedora manifest was accepted")
	}
	if _, err := verifySignedManifest(t.Context(), gpgv, source.Family, source.Releases["44"].Fingerprint, server, nil); err == nil {
		t.Fatal("a valid Fedora 45 manifest was accepted under the Fedora 44 key")
	}
}

func fedora45Index() []fedoraRelease {
	return []fedoraRelease{
		{Version: "45", Arch: "x86_64", Variant: "Server",
			Link:   fedoraPublished + "45/Server/x86_64/iso/Fedora-Server-dvd-x86_64-45-1.4.iso",
			SHA256: "fcc0f623708ddbd7656df152510ba018bad618bfc99879e73809255fb11a48ff", Size: "4100390912"},
		{Version: "45", Arch: "x86_64", Variant: "Server",
			Link:   fedoraPublished + "45/Server/x86_64/iso/Fedora-Server-netinst-x86_64-45-1.4.iso",
			SHA256: "a1e916f139a05955b943cf183b020780cca9c399b02b8f5ec4354c9e5c1dff1a", Size: "1272281088"},
		{Version: "45", Arch: "x86_64", Variant: "Workstation",
			Link:   fedoraPublished + "45/Workstation/x86_64/iso/Fedora-Workstation-Live-45-1.4.x86_64.iso",
			SHA256: "68338c6bfe4f0d64151f2e47efe9f44a8855ad05b460e56b844fb3fa2c9a3beb", Size: "2925092864"},
	}
}

func fedoraFixture(t *testing.T) definition {
	t.Helper()
	definitions, err := sourceDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range definitions {
		if source.ID == "fedora" {
			return source
		}
	}
	t.Fatal("Fedora catalog source is missing")
	return definition{}
}

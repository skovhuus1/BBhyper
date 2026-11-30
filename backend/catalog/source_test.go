package catalog

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestCatalogRecognizesOnlySignedAmd64ReleaseVariants(t *testing.T) {
	source, sums, signature := nobleFixture(t)
	gpgv, err := exec.LookPath("gpgv")
	if err != nil {
		t.Skip("gpgv executable is required for catalog signature tests")
	}
	if err := verifyManifest(t.Context(), gpgv, source, sums, signature); err != nil {
		t.Fatal(err)
	}
	modified := bytes.Replace(sums, []byte("24.04.5.1"), []byte("24.04.6.1"), 1)
	if err := verifyManifest(t.Context(), gpgv, source, modified, signature); err == nil {
		t.Fatal("catalog manifest with a changed release was accepted")
	}
	images, err := candidates(source, sums)
	if err != nil {
		t.Fatal(err)
	}
	if images[0].Filename != "ubuntu-24.04.5.1-desktop-amd64.iso" || images[0].Signer != ubuntuSigner {
		t.Fatalf("unexpected first image: %#v", images[0])
	}
	var server bool
	for _, image := range images {
		if image.Product == "Ubuntu Server" && image.Version == "24.04.5" {
			server = true
			break
		}
	}
	if !server {
		t.Fatal("the Ubuntu 24.04.5 server ISO did not appear in the catalog")
	}
}

func TestCatalogSkipsWithdrawnImagesAndKeepsPublisherDigests(t *testing.T) {
	source, sums, signature := nobleFixture(t)
	gpgv, err := exec.LookPath("gpgv")
	if err != nil {
		t.Skip("gpgv executable is required for catalog signature tests")
	}
	client := &http.Client{Transport: fixtureTransport(func(request *http.Request) (*http.Response, error) {
		name := strings.TrimPrefix(request.URL.Path, "/noble/")
		response := &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: make(http.Header)}
		if request.Method == http.MethodHead {
			switch name {
			case "ubuntu-24.04.5.1-desktop-amd64.iso", "ubuntu-24.04.5-live-server-amd64.iso":
				response.ContentLength = 4000000000
			case "ubuntu-24.04.3-desktop-amd64.iso":
				response.StatusCode = http.StatusForbidden
			default:
				response.StatusCode = http.StatusNotFound
			}
			return response, nil
		}
		switch name {
		case "SHA256SUMS":
			response.Body = io.NopCloser(bytes.NewReader(sums))
		case "SHA256SUMS.gpg":
			response.Body = io.NopCloser(bytes.NewReader(signature))
		default:
			return nil, errors.New("unexpected metadata request")
		}
		return response, nil
	})}
	service := &Service{verifier: gpgv, client: client}
	images, err := service.fetch(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 2 || images[1].Product != "Ubuntu Server" || images[1].Bytes != 4000000000 ||
		images[1].SHA256 != "97f3d7ffb032c3eb3b23d2c8be9cc76e60c2c1f2c0146ba5ba9fe01cafae0fd8" {
		t.Fatalf("unexpected catalog: %#v", images)
	}
}

func TestCatalogRedirectStaysWithApprovedPublisherMirrors(t *testing.T) {
	first, _ := http.NewRequest(http.MethodHead, "https://cdimage.debian.org/debian-cd/current/test.iso", nil)
	for address, allowed := range map[string]bool{
		"https://cdimage.debian.org/test.iso":           true,
		"https://laotzu.ftp.acc.umu.se/debian/test.iso": true,
		"https://ftp.acc.umu.se.example.test/test.iso":  false,
		"http://laotzu.ftp.acc.umu.se/test.iso":         false,
	} {
		redirect, err := http.NewRequest(http.MethodHead, address, nil)
		if err != nil {
			t.Fatal(err)
		}
		if (catalogRedirect(redirect, []*http.Request{first}) == nil) != allowed {
			t.Errorf("unexpected redirect policy for %s", address)
		}
	}
}

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func nobleFixture(t *testing.T) (definition, []byte, []byte) {
	t.Helper()
	definitions, err := sourceDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	sums, err := os.ReadFile("testdata/ubuntu-noble.sums")
	if err != nil {
		t.Fatal(err)
	}
	signature, err := os.ReadFile("testdata/ubuntu-noble.sig")
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range definitions {
		if source.ID == "ubuntu-24.04" {
			return source, sums, signature
		}
	}
	t.Fatal("Ubuntu 24.04 is missing")
	return definition{}, nil, nil
}

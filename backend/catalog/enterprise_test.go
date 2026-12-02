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

func TestEnterpriseCatalogVerifiesPublisherSignaturesAndSelectedBuilds(t *testing.T) {
	gpgv, err := exec.LookPath("gpgv")
	if err != nil {
		t.Skip("gpgv executable is required for catalog signature tests")
	}
	definitions, err := sourceDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		id, fixture, name, profile, endOfLife string
		size                                  int64
	}{
		{"almalinux-10-v2", "almalinux-10-v2", "AlmaLinux-10.3-x86_64_v2-boot.iso", "x86-64-v2", "2035-05-31", 962920448},
		{"rocky-9", "rocky-9", "Rocky-9.9-20261118.0-x86_64-boot.iso", "x86-64-v2", "2032-05-31", 1563197440},
	}
	for _, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			var source definition
			for _, candidate := range definitions {
				if candidate.ID == tt.id {
					source = candidate
					break
				}
			}
			if source.ID == "" {
				t.Fatal("configured source not found")
			}
			manifest, err := os.ReadFile("testdata/" + tt.fixture + ".checksum")
			if err != nil {
				t.Fatal(err)
			}
			var signature []byte
			if source.Signature != "" {
				signature, err = os.ReadFile("testdata/" + tt.fixture + ".checksum.asc")
				if err != nil {
					t.Fatal(err)
				}
			}
			service := &Service{definitions: definitions, verifier: gpgv}
			service.client = &http.Client{Transport: fixtureTransport(func(request *http.Request) (*http.Response, error) {
				response := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}
				name := strings.TrimPrefix(request.URL.String(), source.Base)
				if request.Method == http.MethodHead {
					if name == tt.name {
						response.ContentLength = tt.size
					}
					return response, nil
				}
				switch name {
				case "CHECKSUM":
					response.Body = io.NopCloser(bytes.NewReader(manifest))
				case source.Signature:
					if len(signature) != 0 {
						response.Body = io.NopCloser(bytes.NewReader(signature))
					} else {
						return nil, errors.New("unexpected detached signature")
					}
				default:
					return nil, errors.New("unexpected metadata request")
				}
				return response, nil
			})}
			images, err := service.fetch(t.Context(), source)
			if err != nil || len(images) != 3 {
				t.Fatalf("unexpected catalog: %+v, %v", images, err)
			}
			formats := make(map[string]bool)
			for _, image := range images {
				if !service.trusted(image) || image.CPUProfile != tt.profile || image.EndOfLife != tt.endOfLife ||
					image.Bytes <= 0 || strings.Contains(image.Filename, "-latest-") || formats[image.Format] {
					t.Fatalf("unexpected ISO: %+v", image)
				}
				formats[image.Format] = true
				if image.Format == "netinst" && (image.Filename != tt.name || image.Bytes != tt.size) {
					t.Fatalf("selected the wrong network installer: %+v", image)
				}
			}
			manifest = bytes.Replace(manifest, []byte(tt.name), []byte(strings.Replace(tt.name, "boot", "fake", 1)), 1)
			if _, err := service.fetch(t.Context(), source); err == nil {
				t.Fatal("tampered checksum manifest was accepted")
			}
		})
	}
}

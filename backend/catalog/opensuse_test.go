package catalog

import (
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestLeapCatalogRequiresTheSignedSHA512(t *testing.T) {
	const filename = "Leap-16.1-online-installer-x86_64-Build60.2.install.iso"
	const size = 774897664
	const sum256 = "93aa330fddefd26aab5f79c22f581106e05ad86b9cd246fd04049ccfa181fb39"
	const sum512 = "dd3605a3be177497d71b998bb608d7a276717f0f6670f53a6047067c9551cc665f38430e8e72b6ad5f6e181f0f9294502209991da738d04547a1a32a68471f89"
	gpgv, err := exec.LookPath("gpgv")
	if err != nil {
		t.Skip("gpgv executable is required for catalog signature tests")
	}
	service, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	var source definition
	for _, candidate := range service.definitions {
		if candidate.ID == "opensuse-16.1" {
			source = candidate
			break
		}
	}
	if source.ID == "" {
		t.Fatal("configured source not found")
	}
	read := func(name string) string {
		t.Helper()
		body, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	var links strings.Builder
	for _, name := range []string{
		filename, filename + ".sha512", filename + ".sha512.asc",
		"Leap-16.1-online-installer-x86_64-Build60.10.install.iso",
		"Leap-16.1-online-installer-x86_64.install.iso",
	} {
		fmt.Fprintf(&links, "<a href=\"./%s\">ISO</a>\n", html.EscapeString(name))
	}
	metalink := fmt.Sprintf(`<metalink xmlns="urn:ietf:params:xml:ns:metalink"><file name="%s"><size>%d</size>
		<hash type="sha-256">%s</hash><hash type="sha-512">%s</hash></file></metalink>`, filename, size, sum256, sum512)
	bodies := map[string]string{
		source.Base:                            links.String(),
		source.Base + filename + ".sha512":     read("opensuse-leap.sums"),
		source.Base + filename + ".sha512.asc": read("opensuse-leap.sig"),
		source.Base + filename + ".meta4":      metalink,
	}
	service.verifier = gpgv
	service.client.Transport = fixtureTransport(func(request *http.Request) (*http.Response, error) {
		if request.Method == http.MethodHead && request.URL.String() == suseContent+"distribution/leap/16.1/offline/"+filename {
			return &http.Response{StatusCode: http.StatusOK, ContentLength: size, Body: http.NoBody}, nil
		}
		raw, found := bodies[request.URL.String()]
		if !found {
			return nil, fmt.Errorf("unexpected request %s", request.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(raw))}, nil
	})
	images, err := service.fetch(t.Context(), source)
	if err != nil || len(images) != 1 {
		t.Fatalf("unexpected Leap catalog: %+v, %v", images, err)
	}
	image := images[0]
	if !service.trusted(image) || image.Filename != filename || image.SHA256 != sum256 || image.SHA512 != sum512 ||
		image.Bytes != size || image.Format != "netinst" || image.CPUProfile != "x86-64-v2" {
		t.Fatalf("unexpected verified ISO: %+v", image)
	}
	image.SHA512, image.ID = "", imageID(image.SourceID, image.Filename, image.SHA256)
	if service.trusted(image) {
		t.Fatal("Leap data was accepted without its SHA-512")
	}
	bodies[source.Base+filename+".meta4"] = strings.ReplaceAll(metalink, sum512, strings.Repeat("a", 128))
	if _, err := service.fetch(t.Context(), source); err == nil {
		t.Fatal("Metalink with a different SHA-512 was accepted")
	}
	bodies[source.Base+filename+".meta4"] = metalink
	bodies[source.Base+filename+".sha512"] = strings.ReplaceAll(bodies[source.Base+filename+".sha512"], sum512, strings.Repeat("a", 128))
	if _, err := service.fetch(t.Context(), source); err == nil {
		t.Fatal("an altered signed SHA-512 manifest was accepted")
	}
}

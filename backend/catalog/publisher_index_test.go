package catalog

import (
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"
)

func TestPublisherIndexesAdvanceSupportedSeries(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	mint := []byte(`<table>
		<tr><td>25.2</td><td>Mint</td><td>Cinnamon</td><td>Ubuntu Test</td><td>Long term support release (LTS), supported until April 2031.</td></tr>
		<tr><td>25.10</td><td>Mint</td><td>Cinnamon</td><td>Ubuntu Test</td><td>Long term support release (LTS), supported until April 2031.</td></tr>
		<tr><td>24.3</td><td>Mint</td><td>Cinnamon</td><td>Ubuntu Test</td><td>Long term support release (LTS), supported until April 2026.</td></tr>
		<tr><td>9</td><td>Debian Edition</td><td>Cinnamon</td><td>Debian Test</td><td>Long term support release (LTS).</td></tr>
	</table>`)
	if got := supportedMintReleases(definition{Series: "stable"}, mint, now); !slices.Equal(got, []mintRelease{{"25.10", "2031-04"}}) {
		t.Fatalf("unexpected Linux Mint releases: %+v", got)
	}
	if got := supportedMintReleases(definition{Series: "lmde"}, mint, now); !slices.Equal(got, []mintRelease{{"9", ""}}) {
		t.Fatalf("unexpected Mint Debian editions: %+v", got)
	}
	alpine := []byte(`<table>
		<tr><td><a href="/v3.25/">v3.25</a></td><td>2026-11-25</td><td>3.25-stable</td>
		<td>&nbsp;<a>3.25.2</a>&nbsp;<a>3.25.10</a> <a>8.80.9</a></td><td><time>2028-11-01</time></td><td>main and community</td></tr>
		<tr><td>v3.24</td><td>2026-06-01</td><td>3.24-stable</td><td><a>3.24.4</a></td><td>2028-06-01</td><td>main</td></tr>
		<tr><td>v3.21</td><td>2024-12-01</td><td>3.21-stable</td><td><a>3.21.9</a></td><td>2026-11-01</td><td>main</td></tr>
		<tr><td>edge</td><td></td><td>master</td><td></td><td></td><td>main and community</td></tr>
	</table>`)
	want := []alpineRelease{{"3.25.10", "2028-11-01", "main and community"}, {"3.24.4", "2028-06-01", "main"}}
	if got := supportedAlpineReleases(alpine, now); !slices.Equal(got, want) {
		t.Fatalf("unexpected Alpine releases: %+v", got)
	}
}

func TestLinuxMintChecksumRequiresPublisherSignature(t *testing.T) {
	gpgv, err := exec.LookPath("gpgv")
	if err != nil {
		t.Skip("gpgv executable is required for catalog signature tests")
	}
	manifest, err := os.ReadFile("testdata/linuxmint-22.3.sums")
	if err != nil {
		t.Fatal(err)
	}
	signature, err := os.ReadFile("testdata/linuxmint-22.3.sig")
	if err != nil {
		t.Fatal(err)
	}
	sources, err := sourceDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	mint := slices.IndexFunc(sources, func(item definition) bool { return item.ID == "linuxmint-stable" })
	if mint < 0 {
		t.Fatal("configured source not found")
	}
	source := sources[mint]
	authenticated, err := verifySignedManifest(t.Context(), gpgv, source.Family, source.Fingerprint, manifest, signature)
	if err != nil {
		t.Fatal(err)
	}
	files, err := candidates(source, authenticated)
	if err != nil || len(files) != 3 {
		t.Fatalf("unexpected signed media: %+v, %v", files, err)
	}
	manifest[0] = 'b'
	if _, err := verifySignedManifest(t.Context(), gpgv, source.Family, source.Fingerprint, manifest, signature); err == nil {
		t.Fatal("an altered Linux Mint checksum manifest was accepted")
	}
}

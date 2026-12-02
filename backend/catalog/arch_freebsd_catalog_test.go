package catalog

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestArchReleaseFeedRejectsAnUnknownSignerOrPath(t *testing.T) {
	source := catalogSourceForTest(t, "archlinux-rolling")
	sum := strings.Repeat("a", 64)
	release := fmt.Sprintf(`{"version":"2026.12.01","release_date":"2026-12-01","available":true,
		"iso_url":"/iso/2026.12.01/archlinux-2026.12.01-x86_64.iso","sha256_sum":"%s","pgp_fingerprint":"%s",
		"torrent":{"file_name":"archlinux-2026.12.01-x86_64.iso","file_length":1333084160}}`, sum, source.Fingerprint)
	feed := `{"version":1,"releases":[{"version":"2026.11.01","release_date":"2026-11-01","available":true},` +
		release + `,{"version":"2027.01.01","release_date":"2027-01-01","available":true}]}`
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	image, err := latestArchImage(source, []byte(feed), now)
	if err != nil || image.Version != "2026.12.01" || !image.Rolling || !image.SignatureOnHost || image.SHA256 != sum ||
		image.URL != archMirror+"2026.12.01/archlinux-2026.12.01-x86_64.iso" {
		t.Fatalf("unexpected Arch ISO: %+v, %v", image, err)
	}
	for _, changed := range []string{
		strings.ReplaceAll(feed, source.Fingerprint, strings.Repeat("A", 40)),
		strings.ReplaceAll(feed, "/iso/2026.12.01/", "https://images.example.test/"),
	} {
		if _, err := latestArchImage(source, []byte(changed), now); err == nil {
			t.Fatal("an altered latest Arch ISO was accepted")
		}
	}
}

func TestFreeBSDReleaseIndexKeepsEveryMaintainedRelease(t *testing.T) {
	index := []byte(`<table>
		<tr><td>releng/17.0</td><td>17.0-RELEASE</td><td>August 3, 2027</td><td>April 30, 2028</td></tr>
		<tr><td>releng/16.0</td><td>16.0-RELEASE</td><td>August 3, 2026</td><td>April 30, 2027</td></tr>
		<tr><td><a>releng/15.11</a></td><td>15.11-RELEASE</td><td>June 16, 2026</td><td>June 1, 2027</td></tr>
		<tr><td>releng/15.8</td><td>15.8-RELEASE</td><td>March 10, 2026</td><td>December 31, 2026</td></tr>
		<tr><td>releng/15.0</td><td>15.0-RELEASE</td><td>December 2, 2025</td><td>September 30, 2026</td></tr>
		<tr><td>stable/17</td><td>n/a</td><td>n/a</td><td>January 31, 2030</td></tr>
	</table>`)
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	want := []freeBSDRelease{{"16.0", "2027-04-30"}, {"15.11", "2027-06-01"}, {"15.8", "2026-12-31"}}
	if got := supportedFreeBSDReleases(index, now); !slices.Equal(got, want) {
		t.Fatalf("unexpected supported FreeBSD releases: %+v", got)
	}
}

func TestFreeBSDRejectsAlteredSignedChecksums(t *testing.T) {
	gpgv, err := exec.LookPath("gpgv")
	if err != nil {
		t.Skip("gpgv executable is required for catalog signature tests")
	}
	source := catalogSourceForTest(t, "freebsd-release")
	manifest, err := os.ReadFile("testdata/freebsd-15.1.checksum.asc")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := verifySignedManifest(t.Context(), gpgv, source.Family, source.Fingerprint, manifest, nil)
	if err != nil {
		t.Fatal(err)
	}
	checksums, err := readBSDChecksums(plain, func(name string) bool {
		_, valid := freeBSDImage(source, name)
		return valid
	})
	const boot = "FreeBSD-15.1-RELEASE-amd64-bootonly.iso"
	const digest = "3e74120a59512cefc35840443bdd05087c8a010a27cf8a6fbb4f7450824f092e"
	if err != nil || len(checksums) != 3 || checksums[boot].digest != digest {
		t.Fatalf("unexpected verified FreeBSD media: %+v, %v", checksums, err)
	}
	altered := strings.ReplaceAll(string(manifest), digest, strings.Repeat("a", 64))
	if _, err := verifySignedManifest(t.Context(), gpgv, source.Family, source.Fingerprint, []byte(altered), nil); err == nil {
		t.Fatal("an altered FreeBSD checksum manifest was accepted")
	}
}

func catalogSourceForTest(t *testing.T, id string) definition {
	t.Helper()
	definitions, err := sourceDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range definitions {
		if source.ID == id {
			return source
		}
	}
	t.Fatalf("catalog source %q is missing", id)
	return definition{}
}

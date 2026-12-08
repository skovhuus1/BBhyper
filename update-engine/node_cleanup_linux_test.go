//go:build linux

package update

import (
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanupNodeUpdatesKeepsCurrentRecoveryAndFutureDownloads(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root-owned private update stores")
	}
	system := testNodeRoot(t)
	const cache = "var/lib/bbhyper/node-updates"
	transactions := strings.TrimPrefix(bootUpdateDirectory, "/")
	var keys []ed25519.PublicKey
	build := func(version string, prepare bool) (downloadID, planID string) {
		t.Helper()
		entries := validNodeEntries()
		entries[0].data = "BBHyper " + version + "\n"
		source, key, _ := signedFixtureWithPackage(t, version, "stable", testNodeArchive(t, entries, nil))
		trust := []ed25519.PublicKey{key}
		keys = append(keys, key)
		pkg, err := Stage(t.Context(), source, filepath.Join(system.Name(), cache), Policy{InstalledVersion: "1.1.0", Channel: "stable"}, trust)
		if err != nil {
			t.Fatal(err)
		}
		if !prepare {
			return pkg.ID, ""
		}
		plan, err := PlanNodeUpdate(t.Context(), source, system, "stable", trust)
		if err != nil {
			t.Fatal(err)
		}
		_, err = PrepareNodeUpdate(t.Context(), source, system, filepath.Join(system.Name(), transactions), "stable", plan.PlanID, trust)
		if err != nil {
			t.Fatal(err)
		}
		return pkg.ID, plan.PlanID
	}
	oldDownload, oldPlan := build("1.2.0", true)
	currentDownload, currentPlan := build("1.3.0", true)
	nextDownload, nextPlan := build("1.4.0", true)
	foreign := strings.Repeat("a", 64)
	writeNodeFixture(t, system, filepath.Join(cache, foreign, "owned-by-a-person"), "keep", 0600)
	writeNodeFixture(t, system, "var/lib/bbhyper/content/iso/customer.iso", "keep ISO", 0600)
	writeNodeFixture(t, system, "var/lib/bbhyper/credentials/tls.key", "keep private key", 0600)

	receipt := NodeInstallReceipt{PlanID: currentPlan, ManifestID: currentDownload, Channel: "stable",
		PreviousVersion: "1.2.0", Version: "1.3.0"}
	if err := cleanObsoleteNodeUpdates(t.Context(), system, receipt, keys); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{filepath.Join(cache, oldDownload), filepath.Join(cache, currentDownload), filepath.Join(transactions, oldPlan)} {
		if _, err := system.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("obsolete update data is still present: %s (%v)", name, err)
		}
	}
	for _, name := range []string{
		filepath.Join(cache, nextDownload), filepath.Join(cache, foreign), filepath.Join(transactions, currentPlan),
		filepath.Join(transactions, nextPlan), "var/lib/bbhyper/content/iso/customer.iso", "var/lib/bbhyper/credentials/tls.key",
	} {
		if _, err := system.Lstat(name); err != nil {
			t.Fatalf("required node data disappeared: %s (%v)", name, err)
		}
	}
}

package update

import (
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInstallBootstrapApplication(t *testing.T) {
	if os.Geteuid() != 0 || runtime.GOARCH != "amd64" {
		t.Skip("bootstrap application installation requires Linux root on amd64")
	}
	system := testNodeRoot(t)
	if err := system.Remove(versionPath); err != nil {
		t.Fatal(err)
	}
	source, key, _ := signedFixtureWithPackage(t, "1.2.0", "stable", testNodeArchive(t, validNodeEntries(), nil))
	keys := []ed25519.PublicKey{key}
	cache := filepath.Join(system.Name(), bootstrapCachePath)
	staged, err := Stage(t.Context(), source, cache, Policy{InstalledVersion: "0.0.0"}, keys)
	if err != nil {
		t.Fatal(err)
	}
	store, err := os.OpenRoot(cache)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	writeNodeFixture(t, system, testConfigName, "existing service configuration", 0644)
	install := func(id string) (BootstrapApplication, error) {
		return InstallBootstrapApplication(t.Context(), system, id, "stable", keys)
	}
	if _, err := install(staged.ID); err == nil || (!strings.Contains(err.Error(), "overwrite") && !strings.Contains(err.Error(), "backup size")) {
		t.Fatalf("installation did not refuse existing configuration: %v", err)
	}
	if id, err := readBootstrapJournal(store); err != nil || id != "" {
		t.Fatalf("declined installation left a journal: %s %v", id, err)
	}
	if actual, err := system.ReadFile(testConfigName); err != nil || string(actual) != "existing service configuration" {
		t.Fatalf("declined installation changed the configuration: %q %v", actual, err)
	}
	if _, err := system.Lstat(versionPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("declined installation published a version: %v", err)
	}
	if err := system.Remove(testConfigName); err != nil {
		t.Fatal(err)
	}
	guard := bootstrapGuards[0]
	writeNodeFixture(t, system, guard, bootstrapGuard, 0664)
	if err := system.Chmod(guard, 0664); err != nil {
		t.Fatal(err)
	}
	if _, err := install(staged.ID); err == nil || !strings.Contains(err.Error(), "unexpected content, owner or permissions") {
		t.Fatalf("bootstrap accepted a group-writable startup guard: %v", err)
	}
	if id, err := readBootstrapJournal(store); err != nil || id != "" {
		t.Fatalf("declined startup guard left a journal: %s %v", id, err)
	}
	if err := system.Remove(guard); err != nil {
		t.Fatal(err)
	}
	if err := writeBootstrapConstant(store, bootstrapJournal, staged.ID+"\n", 0600, staged.ID); err != nil {
		t.Fatal(err)
	}
	if err := ensureBootstrapGuards(t.Context(), system, staged.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := install(strings.Repeat("d", 64)); err == nil || !strings.Contains(err.Error(), "another manifest") {
		t.Fatalf("a different manifest was accepted into the transaction: %v", err)
	}
	result, err := install(staged.ID)
	if err != nil || !result.Resumed || result.Reused || result.Version != "1.2.0" || result.Files == 0 {
		t.Fatalf("bootstrap did not resume: %+v %v", result, err)
	}
	if result, err := install(staged.ID); err != nil || !result.Reused || result.Resumed {
		t.Fatalf("committed bootstrap was not recognized: %+v %v", result, err)
	}
	if err := system.Remove(testConfigName); err != nil {
		t.Fatal(err)
	}
	if _, err := install(staged.ID); err == nil || !strings.Contains(err.Error(), "committed bootstrap is missing") {
		t.Fatalf("a missing file in a committed install was ignored: %v", err)
	}
}

package update

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

const testConfigName = "etc/bbhyper/nginx.conf"

func TestPrepareNodeUpdate(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("node release packages currently target amd64")
	}
	system := testNodeRoot(t)
	writeNodeFixture(t, system, testConfigName, "local nginx config", 0640)
	source, key, _ := signedFixtureWithPackage(t, "1.2.0", "stable", testNodeArchive(t, validNodeEntries(), nil))
	keys := []ed25519.PublicKey{key}
	plan, err := PlanNodeUpdate(t.Context(), source, system, "stable", keys)
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(t.TempDir(), "transactions")
	var results [2]PreparedNodeUpdate
	var failures [2]error
	var workers sync.WaitGroup
	for i := range results {
		workers.Go(func() {
			results[i], failures[i] = PrepareNodeUpdate(t.Context(), source, system, directory, "stable", plan.PlanID, keys)
		})
	}
	workers.Wait()
	for _, err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	if results[0].Plan.PlanID != plan.PlanID || results[1].Plan.PlanID != plan.PlanID || results[0].Reused == results[1].Reused {
		t.Fatalf("concurrent prepares did not publish and reuse one plan: %+v", results)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 || entries[0].Name() != plan.PlanID {
		t.Fatalf("unexpected transactions: %v, %v", entries, err)
	}
	stage, err := os.OpenRoot(filepath.Join(directory, plan.PlanID))
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	for _, check := range []struct{ phase, value string }{{"before", "local nginx config"}, {"after", "distribution config"}} {
		file := nodeSnapshotPath(check.phase, testConfigName)
		data, err := stage.ReadFile(file)
		if err != nil || string(data) != check.value {
			t.Fatalf("invalid %s snapshot: %q, %v", check.phase, data, err)
		}
		if info, err := stage.Lstat(file); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("snapshot permissions are not private: %v, %v", info, err)
		}
	}
	for _, file := range plan.Files {
		if file.Path == testConfigName && (file.Before == nil || file.Before.Mode != 0640 || file.Action != "review-config") {
			t.Fatalf("missing original configuration metadata: %+v", file)
		}
	}
	if data, err := system.ReadFile(testConfigName); err != nil || string(data) != "local nginx config" {
		t.Fatalf("preparing touched running system files: %q, %v", data, err)
	}
	if err := stage.WriteFile(nodeSnapshotPath("before", testConfigName), []byte("evil_ nginx config"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareNodeUpdate(t.Context(), source, system, directory, "stable", plan.PlanID, keys); err == nil || !strings.Contains(err.Error(), "does not match the approved plan") {
		t.Fatalf("corrupt backup was not rejected: %v", err)
	}
}

func TestPrepareNodeUpdateRejectsStalePlan(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("node release packages currently target amd64")
	}
	system := testNodeRoot(t)
	writeNodeFixture(t, system, testConfigName, "configuration A", 0644)
	source, key, _ := signedFixtureWithPackage(t, "1.2.0", "stable", testNodeArchive(t, validNodeEntries(), nil))
	keys := []ed25519.PublicKey{key}
	first, err := PlanNodeUpdate(t.Context(), source, system, "stable", keys)
	if err != nil {
		t.Fatal(err)
	}
	writeNodeFixture(t, system, testConfigName, "configuration B", 0644)
	second, err := PlanNodeUpdate(t.Context(), source, system, "stable", keys)
	if err != nil {
		t.Fatal(err)
	}
	if first.PlanID == second.PlanID || first.ID != second.ID {
		t.Fatal("a same-size edit did not change the plan for the same signed release")
	}
	directory := filepath.Join(t.TempDir(), "transactions")
	if _, err := PrepareNodeUpdate(t.Context(), source, system, directory, "stable", first.PlanID, keys); err == nil || !strings.Contains(err.Error(), "changed since approval") {
		t.Fatalf("stale plan was not rejected: %v", err)
	}
	if entries, err := os.ReadDir(directory); err != nil || len(entries) != 0 {
		t.Fatalf("stale plan left transaction files: %v, %v", entries, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := PrepareNodeUpdate(ctx, source, system, directory, "stable", second.PlanID, keys); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if err := os.Chmod(directory, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareNodeUpdate(t.Context(), source, system, directory, "stable", second.PlanID, keys); err == nil || !strings.Contains(err.Error(), "must be private") {
		t.Fatalf("shared transaction directory was accepted: %v", err)
	}
}

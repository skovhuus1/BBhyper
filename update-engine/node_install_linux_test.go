package update

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

type offlineTestFixture struct {
	system *os.Root
	stage  *os.Root
	dir    string
	plan   NodeUpdatePlan
	keys   []ed25519.PublicKey
}

func makeOfflineTestFixture(t *testing.T) offlineTestFixture {
	t.Helper()
	if os.Geteuid() != 0 || runtime.GOARCH != "amd64" {
		t.Skip("offline appliance file installation requires Linux root on amd64")
	}
	system := testNodeRoot(t)
	writeNodeFixture(t, system, testConfigName, "local nginx config", 0640)
	if err := system.Chmod(testConfigName, 0640); err != nil {
		t.Fatal(err)
	}
	if err := system.Chown(testConfigName, 1000, 1001); err != nil {
		t.Fatal(err)
	}
	writeNodeFixture(t, system, "etc/bbhyper/listener.conf", "preserve this generated configuration", 0644)
	source, key, _ := signedFixtureWithPackage(t, "1.2.0", "stable", testNodeArchive(t, validNodeEntries(), nil))
	keys := []ed25519.PublicKey{key}
	plan, err := PlanNodeUpdate(t.Context(), source, system, "stable", keys)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "transactions")
	if _, err := PrepareNodeUpdate(t.Context(), source, system, dir, "stable", plan.PlanID, keys); err != nil {
		t.Fatal(err)
	}
	stage, err := os.OpenRoot(filepath.Join(dir, plan.PlanID))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stage.Close() })
	return offlineTestFixture{system: system, stage: stage, dir: dir, plan: plan, keys: keys}
}

func (fixture offlineTestFixture) update(ctx context.Context, consent, recoverFiles bool) (OfflineNodeUpdate, error) {
	return UpdateOfflineNode(ctx, fixture.system, fixture.dir, fixture.plan.PlanID, "stable", fixture.keys, consent, recoverFiles)
}

func (fixture offlineTestFixture) simulateInterruption(t *testing.T, installed ...string) {
	t.Helper()
	target := nodeInstallSystem{Root: fixture.system}
	if err := installOfflineGuards(target); err != nil {
		t.Fatal(err)
	}
	if err := writeOfflineConstant(fixture.system, offlineUpdateMarker, fixture.plan.PlanID+"\n", 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range installed {
		found := false
		for _, file := range fixture.plan.Files {
			if file.Path == name {
				found = true
				if err := applyOfflineFile(t.Context(), target, fixture.stage, fixture.plan.PlanID, file, false); err != nil {
					t.Fatal(err)
				}
			}
		}
		if !found {
			t.Fatalf("test plan does not contain %s", name)
		}
	}
}

func TestInstallOfflineNode(t *testing.T) {
	fixture := makeOfflineTestFixture(t)
	if _, err := fixture.update(t.Context(), false, false); err == nil || !strings.Contains(err.Error(), "confirm replacement") {
		t.Fatalf("configuration was eligible without consent: %v", err)
	}
	if marker, err := pendingOfflinePlan(fixture.system); err != nil || marker != "" {
		t.Fatalf("declined operation modified the target: %q, %v", marker, err)
	}
	installed, err := fixture.update(t.Context(), true, false)
	if err != nil || installed.State != "installed" || installed.Version != "1.2.0" || installed.Reused {
		t.Fatalf("unexpected result: %+v, %v", installed, err)
	}
	if err := checkOfflineFiles(t.Context(), nodeInstallSystem{Root: fixture.system}, fixture.plan, true, true); err != nil {
		t.Fatal(err)
	}
	if data, err := fixture.system.ReadFile("etc/bbhyper/listener.conf"); err != nil || string(data) != "preserve this generated configuration" {
		t.Fatalf("unmanaged configuration was changed: %q, %v", data, err)
	}
	if marker, err := pendingOfflinePlan(fixture.system); err != nil || marker != "" {
		t.Fatalf("successful operation left the startup block in place: %q, %v", marker, err)
	}
	receipt, err := BootedNodeInstall(fixture.system, installed.Version)
	if err != nil || receipt == nil || receipt.PlanID != fixture.plan.PlanID || receipt.ManifestID != fixture.plan.ID || receipt.PreviousVersion != "1.1.0" {
		t.Fatalf("missing committed receipt: %+v, %v", receipt, err)
	}
	if older, err := BootedNodeInstall(fixture.system, "1.1.0"); err != nil || older != nil {
		t.Fatalf("an old running agent reported the upgrade: %+v, %v", older, err)
	}
	if _, err := fixture.system.Lstat("etc/systemd/system/" + remoteAgentUnit + ".d/90-bbhyper-offline-update.conf"); err != nil {
		t.Fatalf("remote agent is not protected during offline installation: %v", err)
	}
	if installed, err := fixture.update(t.Context(), true, false); err != nil || !installed.Reused {
		t.Fatalf("repeat installation did not recognize the committed update: %+v, %v", installed, err)
	}
	if _, err := fixture.update(t.Context(), false, true); err == nil || !strings.Contains(err.Error(), "no interrupted") {
		t.Fatalf("recovery should not downgrade a committed release: %v", err)
	}
}

func TestRecoverOfflineNode(t *testing.T) {
	fixture := makeOfflineTestFixture(t)
	added := webPath + "/index.html"
	fixture.simulateInterruption(t, testConfigName, added)
	temp := offlineTemporaryName(testConfigName, fixture.plan.PlanID)
	writeNodeFixture(t, fixture.system, temp, "interrupted temporary write", 0600)
	restored, err := fixture.update(t.Context(), false, true)
	if err != nil || restored.State != "restored" || restored.Version != "1.1.0" {
		t.Fatalf("unexpected recovery: %+v, %v", restored, err)
	}
	if err := checkOfflineFiles(t.Context(), nodeInstallSystem{Root: fixture.system}, fixture.plan, false, false); err != nil {
		t.Fatal(err)
	}
	info, err := fixture.system.Lstat(testConfigName)
	if err != nil {
		t.Fatal(err)
	}
	if uid, gid := nodeOwner(info); uid != 1000 || gid != 1001 || info.Mode().Perm() != 0640 {
		t.Fatalf("recovery lost the original metadata: %d:%d %v", uid, gid, info.Mode())
	}
	for _, name := range []string{added, temp, offlineUpdateMarker} {
		if _, err := fixture.system.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("recovery left %q: %v", name, err)
		}
	}
	if receipt, err := readNodeInstallReceipt(fixture.system); err != nil || receipt != nil {
		t.Fatalf("restoring interrupted writes produced an installation receipt: %+v, %v", receipt, err)
	}
}

type cancelAfterConfigChange struct {
	context.Context
	system *os.Root
}

func (c cancelAfterConfigChange) Err() error {
	if current, err := c.system.ReadFile(testConfigName); err == nil && string(current) == "distribution config" {
		return context.Canceled
	}
	return c.Context.Err()
}

func TestInstallOfflineNodeRestoresOnCancellation(t *testing.T) {
	fixture := makeOfflineTestFixture(t)
	ctx := cancelAfterConfigChange{Context: t.Context(), system: fixture.system}
	if _, err := fixture.update(ctx, true, false); !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "managed files were restored") {
		t.Fatalf("expected cancellation with automatic recovery, got %v", err)
	}
	if err := checkOfflineFiles(t.Context(), nodeInstallSystem{Root: fixture.system}, fixture.plan, false, false); err != nil {
		t.Fatal(err)
	}
	if marker, err := pendingOfflinePlan(fixture.system); err != nil || marker != "" {
		t.Fatalf("automatic recovery left the startup block: %q, %v", marker, err)
	}
}

func TestResumeOfflineNodeAfterCommitPoint(t *testing.T) {
	fixture := makeOfflineTestFixture(t)
	names := make([]string, 0, len(fixture.plan.Files))
	for _, file := range fixture.plan.Files {
		if file.Path != versionPath {
			names = append(names, file.Path)
		}
	}
	fixture.simulateInterruption(t, append(names, versionPath)...)
	if receipt, err := BootedNodeInstall(fixture.system, "1.2.0"); err != nil || receipt != nil {
		t.Fatalf("interrupted update appeared committed: %+v, %v", receipt, err)
	}
	installed, err := fixture.update(t.Context(), false, true)
	if err != nil || installed.State != "installed" || !installed.Reused {
		t.Fatalf("the committed version was not reconciled: %+v, %v", installed, err)
	}
	if marker, err := pendingOfflinePlan(fixture.system); err != nil || marker != "" {
		t.Fatalf("reconciliation left the startup block: %q, %v", marker, err)
	}
	if receipt, err := BootedNodeInstall(fixture.system, installed.Version); err != nil || receipt == nil || receipt.PlanID != fixture.plan.PlanID {
		t.Fatalf("reconciliation did not preserve the approved plan: %+v, %v", receipt, err)
	}
}

func TestOfflineNodeRejectsThirdStateAndCorruptSnapshot(t *testing.T) {
	fixture := makeOfflineTestFixture(t)
	fixture.simulateInterruption(t, testConfigName)
	writeNodeFixture(t, fixture.system, testConfigName, "distribution config"[:18]+"!", 0644)
	if _, err := fixture.update(t.Context(), false, true); err == nil || !strings.Contains(err.Error(), "changed since approval") {
		t.Fatalf("recovery accepted an unrelated edit: %v", err)
	}
	if marker, err := pendingOfflinePlan(fixture.system); err != nil || marker != fixture.plan.PlanID {
		t.Fatalf("recovery discarded the pending operation: %q, %v", marker, err)
	}
	if err := fixture.stage.WriteFile(nodeSnapshotPath("after", testConfigName), []byte("altered production!"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.update(t.Context(), true, false); err == nil || !strings.Contains(err.Error(), "does not match the approved plan") {
		t.Fatalf("the altered prepared package copy was accepted: %v", err)
	}
}

func TestOfflineNodeLockAndActiveSystem(t *testing.T) {
	fixture := makeOfflineTestFixture(t)
	lock, err := lockNodeRoot(fixture.system, true)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := fixture.update(t.Context(), true, false); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("second operation obtained the same root lock: %v", err)
	}
	active, err := os.OpenRoot("/")
	if err != nil {
		t.Fatal(err)
	}
	defer active.Close()
	if _, err := UpdateOfflineNode(t.Context(), active, fixture.dir, fixture.plan.PlanID, "stable", fixture.keys, true, false); err == nil || !strings.Contains(err.Error(), "running system") {
		t.Fatalf("the active root was eligible for offline update: %v", err)
	}
}

//go:build linux

package update

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"
)

// CleanupNodeUpdates drops obsolete node-local artifacts after normal startup.
// The latest committed transaction is retained for recovery.
func CleanupNodeUpdates(ctx context.Context) error {
	system, unlock, err := lockBootUpdateRoot()
	if err != nil {
		return err
	}
	defer unlock()
	if _, active, err := bootUpdateTrigger(system); err != nil || active {
		return err
	}
	if err := rejectOtherUpdateTrigger(system); err != nil {
		return nil
	}
	receipt, err := readNodeInstallReceipt(system)
	if err != nil || receipt == nil {
		return err
	}
	receipt, err = BootedNodeInstall(system, receipt.Version)
	if err != nil || receipt == nil {
		return err
	}
	keys, err := loadBootUpdateTrust(system)
	if err != nil {
		return err
	}
	return cleanObsoleteNodeUpdates(ctx, system, *receipt, keys)
}

func cleanObsoleteNodeUpdates(ctx context.Context, system *os.Root, receipt NodeInstallReceipt, keys []ed25519.PublicKey) error {
	return errors.Join(
		cleanNodeUpdateStore(ctx, system, "var/lib/bbhyper/node-updates", receipt, keys, false),
		cleanNodeUpdateStore(ctx, system, strings.TrimPrefix(bootUpdateDirectory, "/"), receipt, keys, true),
	)
}

func cleanNodeUpdateStore(ctx context.Context, system *os.Root, directory string, receipt NodeInstallReceipt, keys []ed25519.PublicKey, transactions bool) error {
	if _, err := system.Lstat(directory); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := validateNodeParent(system, directory+"/.checked", false, false); err != nil {
		return err
	}
	store, err := system.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer store.Close()
	info, err := store.Stat(".")
	if err != nil || !privateNodeDirectory(info) {
		return errors.Join(err, errors.New("Node update storage is not private."))
	}
	entries, err := fs.ReadDir(store.FS(), ".")
	if err != nil {
		return err
	}
	changed := false
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if !entry.IsDir() || !ValidID(name) || name == receipt.PlanID {
			continue
		}
		if obsoleteNodeUpdate(store, name, receipt, keys, transactions) {
			if err := store.RemoveAll(name); err != nil {
				return err
			}
			changed = true
		}
	}
	if changed {
		return syncDirectory(store)
	}
	return nil
}

func obsoleteNodeUpdate(store *os.Root, name string, receipt NodeInstallReceipt, keys []ed25519.PublicKey, transactions bool) bool {
	stage, err := store.OpenRoot(name)
	if err != nil {
		return false
	}
	defer stage.Close()
	info, err := stage.Stat(".")
	if err != nil || !privateNodeDirectory(info) {
		return false
	}
	release, err := readSignedUpdate(stage, keys)
	if err != nil || release.manifest.Channel != receipt.Channel || !VersionAtLeast(receipt.Version, release.manifest.Version) {
		return false
	}
	entries, err := fs.ReadDir(stage.FS(), ".")
	if err != nil {
		return false
	}
	expected := 3 // Package, manifest and signature.
	if transactions {
		expected += 3 // Plan and the two snapshot directories.
	}
	if len(entries) != expected {
		return false
	}
	for _, entry := range entries {
		switch entry.Name() {
		case Package, ManifestFile, SignatureFile:
			if !entry.Type().IsRegular() {
				return false
			}
		case nodePlanFile:
			if !transactions || !entry.Type().IsRegular() {
				return false
			}
		case "before", "after":
			if !transactions || !entry.IsDir() || !knownNodeSnapshots(stage, entry.Name()) {
				return false
			}
		default:
			return false
		}
	}
	if !transactions {
		return name == release.id() && (receipt.Version != release.manifest.Version || receipt.ManifestID == name)
	}
	if release.manifest.Version == receipt.Version {
		return false
	}
	data, err := readMetadata(stage, nodePlanFile, 96<<20)
	var plan NodeUpdatePlan
	if err != nil || json.Unmarshal(data, &plan) != nil || plan.PlanID != name || plan.ID != release.id() {
		return false
	}
	planID, err := nodePlanID(plan)
	return err == nil && planID == name
}

func knownNodeSnapshots(stage *os.Root, directory string) bool {
	entries, err := fs.ReadDir(stage.FS(), directory)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !ValidID(entry.Name()) {
			return false
		}
	}
	return true
}

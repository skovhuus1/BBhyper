package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type OfflineNodeUpdate struct {
	PlanID  string `json:"planId"`
	Version string `json:"version"`
	State   string `json:"state"`
	Reused  bool   `json:"reused"`
}

type nodeInstallSystem struct {
	*os.Root
	boot bool
}

func (s nodeInstallSystem) validateParent(name string, create bool) error {
	return validateNodeParent(s.Root, name, create, !s.boot)
}

// UpdateOfflineNode installs an approved transaction on a mounted, inactive
// appliance filesystem. Recover undoes interrupted writes before commit.
func UpdateOfflineNode(ctx context.Context, system *os.Root, directory, planID, channel string, keys []ed25519.PublicKey, replaceConfig, recoverFiles bool) (OfflineNodeUpdate, error) {
	if os.Geteuid() != 0 {
		return OfflineNodeUpdate{}, errors.New("offline node installation requires root to preserve file ownership")
	}
	lock, err := lockNodeRoot(system, true)
	if err != nil {
		return OfflineNodeUpdate{}, err
	}
	defer lock.Close()
	return updateOfflineNode(ctx, nodeInstallSystem{Root: system}, directory, planID, channel, keys, replaceConfig, recoverFiles)
}

func updateOfflineNode(ctx context.Context, system nodeInstallSystem, directory, planID, channel string, keys []ed25519.PublicKey, replaceConfig, recoverFiles bool) (OfflineNodeUpdate, error) {
	if !ValidID(planID) {
		return OfflineNodeUpdate{}, errors.New("provide the approved node plan ID")
	}
	if err := ctx.Err(); err != nil {
		return OfflineNodeUpdate{}, err
	}
	if err := system.validateParent(offlineUpdateMarker, false); err != nil {
		return OfflineNodeUpdate{}, err
	}
	marker, err := pendingOfflinePlan(system.Root)
	if err != nil {
		return OfflineNodeUpdate{}, err
	}
	if marker != "" && marker != planID {
		return OfflineNodeUpdate{}, fmt.Errorf("offline node update %s must be resolved first", marker)
	}
	if recoverFiles && marker == "" {
		return OfflineNodeUpdate{}, errors.New("the system has no interrupted offline update to recover")
	}
	store, err := openNodeStore(directory)
	if err != nil {
		return OfflineNodeUpdate{}, err
	}
	defer store.Close()
	stage, err := openPreparedNode(store, planID)
	if err != nil {
		return OfflineNodeUpdate{}, err
	}
	defer stage.Close()
	plan, err := verifyOfflinePlan(ctx, stage, planID, channel, keys)
	if err != nil {
		return OfflineNodeUpdate{}, err
	}
	current, err := readNodeVersion(system.Root, plan.Manifest)
	if err != nil {
		return OfflineNodeUpdate{}, err
	}
	return runOfflineNodeUpdate(ctx, system, stage, plan, current, marker != "", replaceConfig, recoverFiles)
}

func lockNodeRoot(system *os.Root, offline bool) (*os.File, error) {
	lock, err := system.Open(".")
	if err != nil {
		return nil, err
	}
	target, targetErr := lock.Stat()
	live, liveErr := os.Stat("/")
	if err := errors.Join(targetErr, liveErr); err != nil {
		lock.Close()
		return nil, err
	}
	if offline && os.SameFile(target, live) {
		lock.Close()
		return nil, errors.New("select an offline system root; the running system cannot be updated here")
	}
	uid, _ := nodeOwner(target)
	if uid != 0 || target.Mode().Perm()&0022 != 0 {
		lock.Close()
		return nil, errors.New("offline root must be owned by root and protected from group and public writes")
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("lock offline system root: %w", err)
	}
	return lock, nil
}

func pendingOfflinePlan(system *os.Root) (string, error) {
	data, err := readMetadata(system, offlineUpdateMarker, 65)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	id, ok := strings.CutSuffix(string(data), "\n")
	if !ok || !ValidID(id) {
		return "", errors.New("invalid offline update marker")
	}
	return id, nil
}

func verifyOfflinePlan(ctx context.Context, stage *os.Root, planID, channel string, keys []ed25519.PublicKey) (NodeUpdatePlan, error) {
	data, err := readMetadata(stage, nodePlanFile, 96<<20)
	if err != nil {
		return NodeUpdatePlan{}, err
	}
	var plan NodeUpdatePlan
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&plan); err != nil || !errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF) {
		return NodeUpdatePlan{}, errors.New("invalid prepared node plan")
	}
	id, err := nodePlanID(plan)
	if err != nil || id != planID || plan.PlanID != planID {
		return NodeUpdatePlan{}, errors.New("prepared node plan does not match the approval")
	}
	release, err := readSignedUpdate(stage, keys)
	if err != nil {
		return NodeUpdatePlan{}, err
	}
	if release.id() != plan.ID || !reflect.DeepEqual(release.manifest, plan.Manifest) {
		return NodeUpdatePlan{}, errors.New("prepared node plan does not match the signed release")
	}
	if err := (Policy{InstalledVersion: plan.InstalledVersion, Channel: channel}).check(release.manifest); err != nil {
		return NodeUpdatePlan{}, err
	}
	archive, err := snapshotNodePackage(ctx, stage, release.packageAsset())
	if err != nil {
		return NodeUpdatePlan{}, err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	candidates, err := inspectNodeArchive(ctx, archive, nil, release.manifest.Version, nil)
	if err != nil {
		return NodeUpdatePlan{}, err
	}
	if len(candidates) != len(plan.Files) {
		return NodeUpdatePlan{}, errors.New("prepared files differ from the signed archive")
	}
	for i, candidate := range candidates {
		file := plan.Files[i]
		if candidate.Path != file.Path || candidate.Size != file.Size || candidate.SHA256 != file.SHA256 || candidate.Mode != file.Mode || file.Action != nodeFileAction(file) {
			return NodeUpdatePlan{}, fmt.Errorf("prepared file %q differs from the signed archive or approved action", file.Path)
		}
		if before := file.Before; before != nil && (before.Size < 0 || before.Size > maxExpandedPackage || !ValidID(before.SHA256) || !before.Mode.IsRegular()) {
			return NodeUpdatePlan{}, fmt.Errorf("invalid backup metadata for %q", file.Path)
		}
	}
	if err := verifyPreparedSnapshots(ctx, stage, plan); err != nil {
		return NodeUpdatePlan{}, err
	}
	return plan, nil
}

func runOfflineNodeUpdate(ctx context.Context, system nodeInstallSystem, stage *os.Root, plan NodeUpdatePlan, current string, interrupted, replaceConfig, recoverFiles bool) (OfflineNodeUpdate, error) {
	if current == plan.Manifest.Version {
		if err := checkOfflineFiles(ctx, system, plan, true, true); err != nil {
			return OfflineNodeUpdate{}, err
		}
		if interrupted {
			if err := commitOfflineNode(system, plan); err != nil {
				return OfflineNodeUpdate{}, err
			}
		}
		return OfflineNodeUpdate{PlanID: plan.PlanID, Version: current, State: "installed", Reused: true}, nil
	}
	if current != plan.InstalledVersion {
		return OfflineNodeUpdate{}, errors.New("offline node version differs from the approved plan")
	}
	if err := checkOfflineFiles(ctx, system, plan, interrupted, false); err != nil {
		return OfflineNodeUpdate{}, err
	}
	if recoverFiles {
		if err := restoreOfflineFiles(ctx, system, stage, plan); err != nil {
			return OfflineNodeUpdate{}, err
		}
		return OfflineNodeUpdate{PlanID: plan.PlanID, Version: current, State: "restored"}, nil
	}
	if err := requireConfigurationApproval(plan, replaceConfig); err != nil {
		return OfflineNodeUpdate{}, err
	}
	if _, err := readNodeInstallReceipt(system.Root); err != nil {
		return OfflineNodeUpdate{}, err
	}
	if err := installOfflineGuards(system); err != nil {
		return OfflineNodeUpdate{}, err
	}
	if !interrupted {
		if err := writeOfflineConstant(system.Root, offlineUpdateMarker, plan.PlanID+"\n", 0600); err != nil {
			return OfflineNodeUpdate{}, err
		}
	}
	if err := installOfflineFiles(ctx, system, stage, plan); err != nil {
		// A failed install before publication of the version record can roll back
		// all managed files. A published version is reconciled as a commit.
		if installed, versionErr := readNodeVersion(system.Root, plan.Manifest); versionErr == nil && installed == plan.InstalledVersion {
			rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
			defer cancel()
			if restoreErr := restoreOfflineFiles(rollback, system, stage, plan); restoreErr != nil {
				return OfflineNodeUpdate{}, errors.Join(err, fmt.Errorf("offline recovery is still required: %w", restoreErr))
			}
			return OfflineNodeUpdate{}, fmt.Errorf("offline installation failed and managed files were restored: %w", err)
		}
		return OfflineNodeUpdate{}, err
	}
	if err := checkOfflineFiles(ctx, system, plan, true, true); err != nil {
		return OfflineNodeUpdate{}, err
	}
	if err := commitOfflineNode(system, plan); err != nil {
		return OfflineNodeUpdate{}, err
	}
	return OfflineNodeUpdate{PlanID: plan.PlanID, Version: plan.Manifest.Version, State: "installed"}, nil
}

func requireConfigurationApproval(plan NodeUpdatePlan, replaceConfig bool) error {
	for _, file := range plan.Files {
		if file.Action == "review-config" && !replaceConfig {
			return fmt.Errorf("approved plan changes %q; confirm replacement of the reviewed configuration", file.Path)
		}
	}
	return nil
}

func commitOfflineNode(system nodeInstallSystem, plan NodeUpdatePlan) error {
	if err := system.validateParent(offlineReceiptFile, false); err != nil {
		return err
	}
	receipt := NodeInstallReceipt{PlanID: plan.PlanID, ManifestID: plan.ID, Channel: plan.Manifest.Channel,
		PreviousVersion: plan.InstalledVersion, Version: plan.Manifest.Version}
	previous, err := readNodeInstallReceipt(system.Root)
	if err != nil {
		return err
	}
	if previous == nil || *previous != receipt {
		data, err := json.Marshal(receipt)
		if err != nil {
			return err
		}
		if err := writeOfflineConstant(system.Root, offlineReceiptFile, string(data)+"\n", 0600); err != nil {
			return err
		}
	}
	return finishOfflineNode(system.Root)
}

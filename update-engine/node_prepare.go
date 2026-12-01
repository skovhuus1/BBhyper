package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"runtime"
)

const nodePlanFile = "plan.json"

var ErrNodePlanChanged = errors.New("node update plan changed since approval")

type PreparedNodeUpdate struct {
	Plan   NodeUpdatePlan `json:"plan"`
	Reused bool           `json:"reused"`
}

// PrepareNodeUpdate freezes the approved release and the originals read from
// the node. It publishes only a complete transaction and leaves the target
// system files untouched.
func PrepareNodeUpdate(ctx context.Context, source, system *os.Root, directory, channel, expectedPlan string, keys []ed25519.PublicKey) (PreparedNodeUpdate, error) {
	if runtime.GOOS != "linux" {
		return PreparedNodeUpdate{}, errors.New("node update preparation requires Linux file permissions")
	}
	if !ValidID(expectedPlan) {
		return PreparedNodeUpdate{}, errors.New("provide the approved node plan ID")
	}
	if err := ctx.Err(); err != nil {
		return PreparedNodeUpdate{}, err
	}
	store, err := openNodeStore(directory)
	if err != nil {
		return PreparedNodeUpdate{}, err
	}
	defer store.Close()
	name := ".incoming-" + rand.Text()
	if err := store.Mkdir(name, 0700); err != nil {
		return PreparedNodeUpdate{}, err
	}
	defer store.RemoveAll(name)
	plan, err := prepareNodeFiles(ctx, store, name, source, system, channel, expectedPlan, keys)
	if err != nil {
		return PreparedNodeUpdate{}, err
	}
	if err := ctx.Err(); err != nil {
		return PreparedNodeUpdate{}, err
	}
	if _, err := store.Lstat(plan.PlanID); err == nil {
		return reusePreparedNode(ctx, store, plan, keys)
	} else if !errors.Is(err, os.ErrNotExist) {
		return PreparedNodeUpdate{}, err
	}
	if err := store.Rename(name, plan.PlanID); err != nil {
		if _, statErr := store.Lstat(plan.PlanID); statErr == nil {
			return reusePreparedNode(ctx, store, plan, keys)
		}
		return PreparedNodeUpdate{}, fmt.Errorf("publish node update backup: %w", err)
	}
	if err := syncDirectory(store); err != nil {
		return PreparedNodeUpdate{}, err
	}
	return PreparedNodeUpdate{Plan: plan}, nil
}

func openNodeStore(directory string) (*os.Root, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return nil, err
	}
	if !privateNodeDirectory(info) {
		return nil, errors.New("node transaction directory must be private and owned by the caller")
	}
	store, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	opened, err := store.Stat(".")
	if err != nil || !os.SameFile(info, opened) || !privateNodeDirectory(opened) {
		store.Close()
		return nil, errors.New("node transaction directory changed while opening")
	}
	return store, nil
}

func privateNodeDirectory(info os.FileInfo) bool {
	uid, _ := nodeOwner(info)
	return info.IsDir() && info.Mode().Perm() == 0700 && int(uid) == os.Geteuid()
}

func prepareNodeFiles(ctx context.Context, store *os.Root, name string, source, system *os.Root, channel, expectedPlan string, keys []ed25519.PublicKey) (NodeUpdatePlan, error) {
	stage, err := store.OpenRoot(name)
	if err != nil {
		return NodeUpdatePlan{}, err
	}
	defer stage.Close()
	for _, dir := range []string{"before", "after"} {
		if err := stage.Mkdir(dir, 0700); err != nil {
			return NodeUpdatePlan{}, err
		}
	}
	plan, err := planNodeUpdate(ctx, source, system, channel, keys, stage)
	if err != nil {
		return NodeUpdatePlan{}, err
	}
	if plan.PlanID != expectedPlan {
		return NodeUpdatePlan{}, ErrNodePlanChanged
	}
	data, err := json.Marshal(plan)
	if err != nil {
		return NodeUpdatePlan{}, err
	}
	if err := writeSyncedFile(stage, nodePlanFile, bytes.NewReader(data)); err != nil {
		return NodeUpdatePlan{}, err
	}
	for _, dir := range []string{"before", "after"} {
		root, err := stage.OpenRoot(dir)
		if err != nil {
			return NodeUpdatePlan{}, err
		}
		if err := errors.Join(syncDirectory(root), root.Close()); err != nil {
			return NodeUpdatePlan{}, err
		}
	}
	return plan, syncDirectory(stage)
}

func nodeSnapshotPath(phase, file string) string {
	hash := sha256.Sum256([]byte(file))
	return path.Join(phase, hex.EncodeToString(hash[:]))
}

func saveNodeRelease(ctx context.Context, stage *os.Root, release signedUpdate, archive *os.File) error {
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := writeSyncedFile(stage, Package, contextReader{ctx: ctx, reader: archive}); err != nil {
		return err
	}
	if err := writeSyncedFile(stage, ManifestFile, bytes.NewReader(release.payload)); err != nil {
		return err
	}
	return writeSyncedFile(stage, SignatureFile, bytes.NewReader(release.signature))
}

func reusePreparedNode(ctx context.Context, store *os.Root, plan NodeUpdatePlan, keys []ed25519.PublicKey) (PreparedNodeUpdate, error) {
	stage, err := openPreparedNode(store, plan.PlanID)
	if err != nil {
		return PreparedNodeUpdate{}, err
	}
	defer stage.Close()
	data, err := json.Marshal(plan)
	if err != nil {
		return PreparedNodeUpdate{}, err
	}
	saved, err := readMetadata(stage, nodePlanFile, int64(len(data)))
	if err != nil || !bytes.Equal(saved, data) {
		return PreparedNodeUpdate{}, errors.New("existing node transaction does not match the approved plan")
	}
	release, err := readSignedUpdate(stage, keys)
	if err != nil {
		return PreparedNodeUpdate{}, err
	}
	if release.id() != plan.ID {
		return PreparedNodeUpdate{}, errors.New("existing node transaction has a different release")
	}
	if err := verifyNodeSnapshot(ctx, stage, Package, release.packageAsset().Size, release.packageAsset().SHA256); err != nil {
		return PreparedNodeUpdate{}, err
	}
	if err := verifyPreparedSnapshots(ctx, stage, plan); err != nil {
		return PreparedNodeUpdate{}, err
	}
	if err := syncDirectory(store); err != nil {
		return PreparedNodeUpdate{}, err
	}
	return PreparedNodeUpdate{Plan: plan, Reused: true}, nil
}

func openPreparedNode(store *os.Root, planID string) (*os.Root, error) {
	info, err := store.Lstat(planID)
	if err != nil {
		return nil, err
	}
	if !privateNodeDirectory(info) {
		return nil, errors.New("existing node transaction is not a private directory")
	}
	stage, err := store.OpenRoot(planID)
	if err != nil {
		return nil, err
	}
	opened, err := stage.Stat(".")
	if err != nil || !os.SameFile(info, opened) || !privateNodeDirectory(opened) {
		stage.Close()
		return nil, errors.New("prepared update directory changed while opening")
	}
	return stage, nil
}

func verifyPreparedSnapshots(ctx context.Context, stage *os.Root, plan NodeUpdatePlan) error {
	for _, dir := range []string{"before", "after"} {
		info, err := stage.Lstat(dir)
		if err != nil || !privateNodeDirectory(info) {
			return fmt.Errorf("existing node transaction has an invalid %s directory", dir)
		}
	}
	for _, file := range plan.Files {
		if err := verifyNodeSnapshot(ctx, stage, nodeSnapshotPath("after", file.Path), file.Size, file.SHA256); err != nil {
			return err
		}
		if file.Before != nil {
			if err := verifyNodeSnapshot(ctx, stage, nodeSnapshotPath("before", file.Path), file.Before.Size, file.Before.SHA256); err != nil {
				return err
			}
		}
	}
	return nil
}

func verifyNodeSnapshot(ctx context.Context, stage *os.Root, name string, size int64, checksum string) error {
	state, err := inspectInstalledFile(ctx, stage, name, nil, size)
	if err != nil {
		return err
	}
	if state == nil || state.Size != size || state.SHA256 != checksum {
		return fmt.Errorf("node transaction file %q does not match the approved plan", name)
	}
	return nil
}

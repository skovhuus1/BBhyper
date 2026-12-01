package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

func validateOfflineParent(system *os.Root, name string, create bool) error {
	return validateNodeParent(system, name, create, true)
}

func validateNodeParent(system *os.Root, name string, create, offline bool) error {
	directory := "."
	for component := range strings.SplitSeq(path.Dir(name), "/") {
		directory = path.Join(directory, component)
		info, err := system.Lstat(directory)
		if errors.Is(err, os.ErrNotExist) {
			if !create {
				return nil
			}
			if err := system.Mkdir(directory, 0755); err != nil {
				return err
			}
			if err := system.Chmod(directory, 0755); err != nil {
				return err
			}
			if err := syncNodeSubdirectory(system, directory); err != nil {
				return err
			}
			if err := syncNodeSubdirectory(system, path.Dir(directory)); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		uid, _ := nodeOwner(info)
		if !info.IsDir() || uid != 0 || info.Mode().Perm()&0022 != 0 {
			return fmt.Errorf("offline directory %q must be a root-owned directory without group or public write access", directory)
		}
		if offline {
			if live, err := os.Stat("/" + directory); err == nil && os.SameFile(info, live) {
				return fmt.Errorf("offline directory %q refers to a running system directory", directory)
			} else if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func syncNodeSubdirectory(system *os.Root, directory string) error {
	root, err := system.OpenRoot(directory)
	if err != nil {
		return err
	}
	return errors.Join(syncDirectory(root), root.Close())
}

func installOfflineGuards(system *os.Root) error {
	guard := "[Unit]\nAssertPathExists=!/" + offlineUpdateMarker + "\n"
	for _, unit := range []string{"bbh-manager.service", "bbh-agent.service", remoteAgentUnit} {
		name := "etc/systemd/system/" + unit + ".d/90-bbhyper-offline-update.conf"
		if err := validateOfflineParent(system, name, true); err != nil {
			return err
		}
		data, err := readMetadata(system, name, int64(len(guard)))
		if errors.Is(err, os.ErrNotExist) {
			if err := writeOfflineConstant(system, name, guard, 0644); err != nil {
				return err
			}
			continue
		}
		if err != nil || string(data) != guard {
			return fmt.Errorf("existing startup guard %q has an unexpected definition", name)
		}
	}
	return nil
}

func finishOfflineNode(system *os.Root) error {
	if err := system.Remove(offlineUpdateMarker); err != nil {
		return err
	}
	return syncNodeSubdirectory(system, path.Dir(offlineUpdateMarker))
}

func proposedOfflineFile(file NodeUpdateFile) *NodeFileState {
	return &NodeFileState{Size: file.Size, SHA256: file.SHA256, Mode: file.Mode}
}

func sameNodeFile(first, second *NodeFileState) bool {
	if first == nil || second == nil {
		return first == second
	}
	return *first == *second
}

func readOfflineFile(ctx context.Context, system *os.Root, file NodeUpdateFile) (*NodeFileState, error) {
	if err := validateOfflineParent(system, file.Path, false); err != nil {
		return nil, err
	}
	maxSize := file.Size
	if file.Before != nil {
		maxSize = max(maxSize, file.Before.Size)
	}
	state, err := inspectInstalledFile(ctx, system, file.Path, nil, maxSize)
	if err != nil {
		return nil, fmt.Errorf("check offline file %q: %w", file.Path, err)
	}
	return state, nil
}

func checkOfflineFiles(ctx context.Context, system *os.Root, plan NodeUpdatePlan, allowInstalled, requireInstalled bool) error {
	for _, file := range plan.Files {
		current, err := readOfflineFile(ctx, system, file)
		if err != nil {
			return err
		}
		if allowInstalled && sameNodeFile(current, proposedOfflineFile(file)) {
			continue
		}
		if requireInstalled || !sameNodeFile(current, file.Before) {
			return fmt.Errorf("offline file %q changed since approval", file.Path)
		}
		if current != nil && file.Action != "keep" {
			if err := checkRestorableMetadata(system, file.Path); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkRestorableMetadata(system *os.Root, name string) error {
	file, err := system.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &stat); err != nil {
		return err
	}
	attributes, err := unix.Flistxattr(int(file.Fd()), nil)
	if errors.Is(err, unix.ENOTSUP) {
		attributes = 0
	} else if err != nil {
		return err
	}
	if stat.Nlink != 1 || attributes != 0 {
		return fmt.Errorf("offline file %q has hard links or extended attributes that this backup cannot restore", name)
	}
	return nil
}

func installOfflineFiles(ctx context.Context, system, stage *os.Root, plan NodeUpdatePlan) error {
	var version NodeUpdateFile
	for _, file := range plan.Files {
		if file.Path == versionPath {
			version = file
			continue
		}
		if err := applyOfflineFile(ctx, system, stage, plan.PlanID, file, false); err != nil {
			return err
		}
	}
	if version.Path == "" {
		return errors.New("offline update is missing the version record")
	}
	return applyOfflineFile(ctx, system, stage, plan.PlanID, version, false)
}

func restoreOfflineFiles(ctx context.Context, system, stage *os.Root, plan NodeUpdatePlan) error {
	if err := checkOfflineFiles(ctx, system, plan, true, false); err != nil {
		return err
	}
	for _, file := range slices.Backward(plan.Files) {
		if err := applyOfflineFile(ctx, system, stage, plan.PlanID, file, true); err != nil {
			return err
		}
	}
	return finishOfflineNode(system)
}

func applyOfflineFile(ctx context.Context, system, stage *os.Root, planID string, file NodeUpdateFile, restore bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := readOfflineFile(ctx, system, file)
	if err != nil {
		return err
	}
	desired, alternative := proposedOfflineFile(file), file.Before
	phase := "after"
	if restore {
		desired, alternative = alternative, desired
		phase = "before"
	}
	if !sameNodeFile(current, desired) && !sameNodeFile(current, alternative) {
		return fmt.Errorf("offline file %q changed while installing", file.Path)
	}
	temp := offlineTemporaryName(file.Path, planID)
	if err := removeOfflineTemporary(system, temp); err != nil {
		return err
	}
	if sameNodeFile(current, desired) {
		if current != nil {
			return syncNodeSubdirectory(system, path.Dir(file.Path))
		}
		return nil
	}
	if current != nil {
		if err := checkRestorableMetadata(system, file.Path); err != nil {
			return err
		}
	}
	if desired == nil {
		if err := system.Remove(file.Path); err != nil {
			return err
		}
		return syncNodeSubdirectory(system, path.Dir(file.Path))
	}
	if err := validateOfflineParent(system, file.Path, true); err != nil {
		return err
	}
	input, err := stage.Open(nodeSnapshotPath(phase, file.Path))
	if err != nil {
		return err
	}
	defer input.Close()
	return replaceOfflineFile(system, file.Path, temp, contextReader{ctx: ctx, reader: input}, *desired)
}

func offlineTemporaryName(name, planID string) string {
	hash := sha256.Sum256([]byte(planID + "\x00" + name))
	return path.Join(path.Dir(name), ".bbhyper-offline-"+hex.EncodeToString(hash[:]))
}

func removeOfflineTemporary(system *os.Root, name string) error {
	info, err := system.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	uid, _ := nodeOwner(info)
	if !info.Mode().IsRegular() || uid != 0 {
		return fmt.Errorf("offline update temporary path %q has an unexpected owner or type", name)
	}
	if err := system.Remove(name); err != nil {
		return err
	}
	return syncNodeSubdirectory(system, path.Dir(name))
}

func writeOfflineConstant(system *os.Root, name, data string, mode os.FileMode) error {
	sum := sha256.Sum256([]byte(data))
	temp := offlineTemporaryName(name, "metadata")
	if err := removeOfflineTemporary(system, temp); err != nil {
		return err
	}
	state := NodeFileState{Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:]), Mode: mode}
	return replaceOfflineFile(system, name, temp, strings.NewReader(data), state)
}

func replaceOfflineFile(system *os.Root, name, temp string, input io.Reader, state NodeFileState) error {
	return publishNodeFile(system, name, temp, input, state, true)
}

func publishNodeFile(system *os.Root, name, temp string, input io.Reader, state NodeFileState, replace bool) error {
	file, err := system.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer system.Remove(temp)
	err = writeOfflineFile(file, input, state)
	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("write offline file %q: %w", name, err)
	}
	if replace {
		err = system.Rename(temp, name)
	} else {
		err = system.Link(temp, name)
	}
	if err != nil {
		return err
	}
	if !replace {
		if err := system.Remove(temp); err != nil {
			return err
		}
	}
	return syncNodeSubdirectory(system, path.Dir(name))
}

func writeOfflineFile(file *os.File, input io.Reader, state NodeFileState) error {
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(input, state.Size+1))
	if err != nil {
		return err
	}
	if n != state.Size || hex.EncodeToString(hash.Sum(nil)) != state.SHA256 {
		return errors.New("prepared file bytes changed during installation")
	}
	if err := file.Chown(int(state.UID), int(state.GID)); err != nil {
		return err
	}
	if err := file.Chmod(state.Mode); err != nil {
		return err
	}
	return file.Sync()
}

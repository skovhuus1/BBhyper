package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

const bootstrapJournal = "application-manifest"
const bootstrapWorkspace = ".application-stage"

type BootstrapApplication struct {
	ManifestID      string `json:"manifestId"`
	Version         string `json:"version"`
	Files           int    `json:"files"`
	Resumed         bool   `json:"resumed"`
	Reused          bool   `json:"reused"`
	agentUnitSHA256 string
}

// InstallBootstrapApplication installs the signed application files of a fresh
// node. A durable manifest journal binds every retry to the same release. The
// version record is published last, after all other files are verified.
func InstallBootstrapApplication(ctx context.Context, system *os.Root, id, channel string, keys []ed25519.PublicKey) (BootstrapApplication, error) {
	if os.Geteuid() != 0 || !ValidID(id) || !ValidChannel(channel) {
		return BootstrapApplication{}, errors.New("bootstrap installation requires root, an approved manifest ID and a channel")
	}
	if err := ctx.Err(); err != nil {
		return BootstrapApplication{}, err
	}
	lock, err := lockNodeRoot(system, false)
	if err != nil {
		return BootstrapApplication{}, err
	}
	defer lock.Close()
	if err := requireNodePlatform(system, "amd64", "trixie"); err != nil {
		return BootstrapApplication{}, err
	}
	if err := validateNodeParent(system, path.Join(bootstrapCachePath, bootstrapJournal), false, false); err != nil {
		return BootstrapApplication{}, err
	}
	store, err := openPreparedNode(system, bootstrapCachePath)
	if err != nil {
		return BootstrapApplication{}, err
	}
	defer store.Close()
	previous, err := readBootstrapJournal(store)
	if err != nil {
		return BootstrapApplication{}, err
	}
	if previous != "" && previous != id {
		return BootstrapApplication{}, errors.New("an existing bootstrap transaction is bound to another manifest")
	}
	source, err := openPreparedNode(store, id)
	if err != nil {
		return BootstrapApplication{}, err
	}
	defer source.Close()
	release, err := readSignedUpdate(source, keys)
	if err != nil {
		return BootstrapApplication{}, err
	}
	if release.id() != id || bootstrapPolicy(channel, release.manifest) != nil {
		return BootstrapApplication{}, errors.New("cached bootstrap release differs from the approved manifest or channel")
	}
	stage, err := openBootstrapWorkspace(store)
	if err != nil {
		return BootstrapApplication{}, err
	}
	defer store.RemoveAll(bootstrapWorkspace)
	defer stage.Close()
	archive, err := stage.OpenFile(Package, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return BootstrapApplication{}, err
	}
	defer archive.Close()
	if err := copyVerifiedNodePackage(ctx, source, release.packageAsset(), archive); err != nil {
		return BootstrapApplication{}, err
	}
	files, err := inspectNodeArchive(ctx, archive, nil, release.manifest.Version, stage)
	if err != nil {
		return BootstrapApplication{}, err
	}
	return applyBootstrapApplication(ctx, system, store, stage, id, previous, release.manifest.Version, files)
}

func readBootstrapJournal(store *os.Root) (string, error) {
	info, err := store.Lstat(bootstrapJournal)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	uid, gid := nodeOwner(info)
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || uid != 0 || gid != 0 {
		return "", errors.New("bootstrap manifest journal is not a private root file")
	}
	data, err := readMetadata(store, bootstrapJournal, 65)
	if err != nil {
		return "", err
	}
	id, ok := strings.CutSuffix(string(data), "\n")
	if !ok || !ValidID(id) {
		return "", errors.New("invalid bootstrap manifest journal")
	}
	return id, nil
}

func openBootstrapWorkspace(store *os.Root) (*os.Root, error) {
	info, err := store.Lstat(bootstrapWorkspace)
	if err == nil {
		if !privateNodeDirectory(info) {
			return nil, errors.New("the interrupted bootstrap workspace is not private")
		}
		if err := store.RemoveAll(bootstrapWorkspace); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := store.Mkdir(bootstrapWorkspace, 0700); err != nil {
		return nil, err
	}
	stage, err := store.OpenRoot(bootstrapWorkspace)
	if err != nil {
		return nil, err
	}
	if err := stage.Mkdir("after", 0700); err != nil {
		stage.Close()
		return nil, err
	}
	return stage, nil
}

func applyBootstrapApplication(ctx context.Context, system, store, stage *os.Root, id, previous, version string, files []NodeUpdateFile) (BootstrapApplication, error) {
	result := BootstrapApplication{ManifestID: id, Version: version, Files: len(files), Resumed: previous != ""}
	var pending []NodeUpdateFile
	var commit NodeUpdateFile
	for _, file := range files {
		if file.Path == localAgentUnitPath {
			result.agentUnitSHA256 = file.SHA256
		}
		if err := validateNodeParent(system, file.Path, false, false); err != nil {
			return BootstrapApplication{}, err
		}
		current, err := inspectInstalledFile(ctx, system, file.Path, nil, file.Size)
		if err != nil {
			return BootstrapApplication{}, fmt.Errorf("check bootstrap file %q: %w", file.Path, err)
		}
		if current != nil {
			if previous == "" || !sameNodeFile(current, proposedOfflineFile(file)) {
				return BootstrapApplication{}, fmt.Errorf("bootstrap would overwrite existing file %q", file.Path)
			}
			if err := removeOfflineTemporary(system, bootstrapTemporary(file.Path, id)); err != nil {
				return BootstrapApplication{}, err
			}
			if err := syncNodeSubdirectory(system, path.Dir(file.Path)); err != nil {
				return BootstrapApplication{}, err
			}
			continue
		}
		if file.Path == versionPath {
			commit = file
		} else {
			pending = append(pending, file)
		}
	}
	if commit.Path == "" {
		if len(pending) != 0 {
			return BootstrapApplication{}, errors.New("a committed bootstrap is missing application files")
		}
		if err := ensureBootstrapGuards(ctx, system, id, false); err != nil {
			return BootstrapApplication{}, err
		}
		result.Resumed, result.Reused = false, true
		return result, removeOfflineTemporary(store, bootstrapTemporary(bootstrapJournal, id))
	}
	if _, err := system.Lstat("etc/bbhyper-agent/agent-id"); !errors.Is(err, os.ErrNotExist) {
		return BootstrapApplication{}, errors.New("the node already has a BBHyper agent identity")
	}
	if err := ensureBootstrapGuards(ctx, system, id, false); err != nil {
		return BootstrapApplication{}, err
	}
	if previous == "" {
		if err := writeBootstrapConstant(store, bootstrapJournal, id+"\n", 0600, id); err != nil {
			return BootstrapApplication{}, err
		}
	} else if err := removeOfflineTemporary(store, bootstrapTemporary(bootstrapJournal, id)); err != nil {
		return BootstrapApplication{}, err
	}
	if err := ensureBootstrapGuards(ctx, system, id, true); err != nil {
		return BootstrapApplication{}, err
	}
	for _, file := range append(pending, commit) {
		if err := applyBootstrapFile(ctx, system, stage, id, file); err != nil {
			return BootstrapApplication{}, err
		}
	}
	return result, nil
}

const bootstrapGuard = "[Unit]\nAssertPathExists=/" + versionPath + "\n"

var bootstrapGuards = []string{
	"etc/systemd/system/bbh-init.service.d/90-bbhyper-bootstrap.conf",
	"etc/systemd/system/bbh-manager.service.d/90-bbhyper-bootstrap.conf",
	"etc/systemd/system/bbh-agent.service.d/90-bbhyper-bootstrap.conf",
}

func ensureBootstrapGuards(ctx context.Context, system *os.Root, id string, create bool) error {
	expected := bootstrapConstantState(bootstrapGuard, 0644)
	for _, name := range bootstrapGuards {
		if err := validateNodeParent(system, name, create, false); err != nil {
			return err
		}
		current, err := inspectInstalledFile(ctx, system, name, nil, expected.Size)
		if err != nil || (current != nil && !sameNodeFile(current, &expected)) {
			return fmt.Errorf("bootstrap startup guard %q has unexpected content, owner or permissions", name)
		}
		if !create {
			continue
		}
		if current == nil {
			if err := publishBootstrapFile(system, name, id, strings.NewReader(bootstrapGuard), expected); err != nil {
				return err
			}
		} else {
			if err := removeOfflineTemporary(system, bootstrapTemporary(name, id)); err != nil {
				return err
			}
			if err := syncNodeSubdirectory(system, path.Dir(name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func applyBootstrapFile(ctx context.Context, system, stage *os.Root, id string, file NodeUpdateFile) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateNodeParent(system, file.Path, true, false); err != nil {
		return err
	}
	input, err := stage.Open(nodeSnapshotPath("after", file.Path))
	if err != nil {
		return err
	}
	defer input.Close()
	return publishBootstrapFile(system, file.Path, id, contextReader{ctx: ctx, reader: input}, *proposedOfflineFile(file))
}

func writeBootstrapConstant(root *os.Root, name, data string, mode os.FileMode, id string) error {
	return publishBootstrapFile(root, name, id, strings.NewReader(data), bootstrapConstantState(data, mode))
}

func bootstrapConstantState(data string, mode os.FileMode) NodeFileState {
	hash := sha256.Sum256([]byte(data))
	return NodeFileState{Size: int64(len(data)), SHA256: hex.EncodeToString(hash[:]), Mode: mode}
}

func publishBootstrapFile(root *os.Root, name, id string, input io.Reader, state NodeFileState) error {
	temp := bootstrapTemporary(name, id)
	if err := removeOfflineTemporary(root, temp); err != nil {
		return err
	}
	return publishNodeFile(root, name, temp, input, state, false)
}

func bootstrapTemporary(name, id string) string {
	hash := sha256.Sum256([]byte(id + "\x00" + name))
	return path.Join(path.Dir(name), ".bbhyper-bootstrap-"+hex.EncodeToString(hash[:]))
}

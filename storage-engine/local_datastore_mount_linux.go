package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	localDatastoreConfig = "/etc/bbhyper/local-datastores"
	localDatastoreRoot   = "/mnt/bbhyper-backup-volumes"
	localDatastoreCheck  = "bbh-local-datastore-check@.service"
)

type localDatastoreDefinition struct {
	Name        string                   `json:"name"`
	Source      LocalDatastoreFilesystem `json:"source"`
	OperationID string                   `json:"operationId,omitempty"`
}

func LocalDatastoreReady() bool {
	for _, path := range []string{
		"/run/systemd/system",
		"/etc/systemd/system/" + localDatastoreCheck, localDatastoreConfig,
	} {
		if _, err := os.Stat(path); err != nil {
			return false
		}
	}
	generator, err := os.Lstat("/usr/lib/systemd/system-generators/bbh-local-datastores")
	return err == nil && generator.Mode().IsRegular() && generator.Mode().Perm()&0100 != 0 && localDatastoreFormatTools()
}

func CreateLocalDatastore(ctx context.Context, jobID string, plan LocalDatastorePlan) (LocalDatastoreFilesystem, error) {
	if !plan.Valid() || !localDatastoreUUID.MatchString(jobID) || !LocalDatastoreReady() {
		return LocalDatastoreFilesystem{}, ErrLocalDatastoreUnsupported
	}
	return registerLocalDatastore(ctx, jobID, plan.Name, jobID, func() (LocalDatastoreFilesystem, error) {
		return PrepareLocalDatastoreFilesystem(ctx, jobID, plan)
	})
}

func ImportLocalDatastore(ctx context.Context, jobID string, plan LocalDatastorePlan, uuid string) (LocalDatastoreFilesystem, error) {
	if !plan.Valid() || !localDatastoreUUID.MatchString(jobID) || !localDatastoreUUID.MatchString(uuid) || !LocalDatastoreReady() {
		return LocalDatastoreFilesystem{}, ErrLocalDatastoreUnsupported
	}
	return registerLocalDatastore(ctx, jobID, plan.Name, uuid, func() (LocalDatastoreFilesystem, error) {
		return prepareLocalDatastoreImport(ctx, plan.Disk, uuid)
	})
}

func registerLocalDatastore(ctx context.Context, jobID, name, uuid string, prepare func() (LocalDatastoreFilesystem, error)) (LocalDatastoreFilesystem, error) {
	unlock, err := lockLocalDatastores()
	if err != nil {
		return LocalDatastoreFilesystem{}, err
	}
	defer unlock()
	current, err := readLocalDatastore(localDatastoreConfig, name)
	if errors.Is(err, os.ErrNotExist) {
		if err := verifyUncoveredDatastorePath(name); err != nil {
			return LocalDatastoreFilesystem{}, err
		}
		registered, err := localDatastoreDefinitions()
		if err != nil {
			return LocalDatastoreFilesystem{}, err
		}
		for _, definition := range registered {
			if definition.Source.UUID == uuid {
				return LocalDatastoreFilesystem{}, ErrLocalDatastoreDiskChanged
			}
		}
		source, err := prepare()
		if err != nil {
			return LocalDatastoreFilesystem{}, fmt.Errorf("prepare filesystem: %w", err)
		}
		current = localDatastoreDefinition{Name: name, Source: source, OperationID: jobID}
		if err := saveLocalDatastore(current); err != nil {
			return LocalDatastoreFilesystem{}, fmt.Errorf("save definition: %w", errors.Join(ErrLocalDatastoreUnconfirmed, err))
		}
	} else if err != nil || current.Source.UUID != uuid ||
		(current.OperationID != jobID && !(current.OperationID == "" && uuid == jobID)) {
		return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreDiskChanged, err)
	}
	if localDatastoreMounted(current) {
		if err := VerifyLocalDatastoreSource(ctx, current.Name); err != nil {
			return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreUnconfirmed, err)
		}
		return current.Source, nil
	}
	if err := verifyUncoveredDatastorePath(name); err != nil {
		return LocalDatastoreFilesystem{}, err
	}
	if err := localDatastoreSystemctl(ctx, "daemon-reload"); err != nil {
		return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	if err := localDatastoreSystemctl(ctx, "start", localDatastoreUnit(name)); err != nil {
		return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	if !localDatastoreMounted(current) {
		return LocalDatastoreFilesystem{}, fmt.Errorf("check mount identity: %w", ErrLocalDatastoreUnconfirmed)
	}
	if err := VerifyLocalDatastoreSource(ctx, current.Name); err != nil {
		return LocalDatastoreFilesystem{}, errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	return current.Source, nil
}

func ListLocalDatastores(ctx context.Context) (LocalDatastoreInventory, error) {
	if !LocalDatastoreReady() {
		return LocalDatastoreInventory{}, ErrLocalDatastoreUnsupported
	}
	candidates, err := ReadLocalDatastoreCandidates(ctx)
	if err != nil {
		return LocalDatastoreInventory{}, err
	}
	definitions, err := localDatastoreDefinitions()
	if err != nil {
		return LocalDatastoreInventory{}, err
	}
	result := LocalDatastoreInventory{XFSFormat: xfsFormatReady(), ZFSPoolCandidates: candidates, Datastores: []LocalDatastore{}}
	registered := make(map[string]bool, len(definitions))
	for _, definition := range definitions {
		store := LocalDatastore{Name: definition.Name, LocalDatastoreFilesystem: definition.Source}
		if path, err := filepath.EvalSymlinks(definition.Source.mountDevice()); err == nil && zfsKernelDevice.MatchString(path) {
			store.Device = path
			store.Parent = localPhysicalParent(path)
			store.Mounted = localDatastoreMounted(definition)
		}
		registered[store.UUID] = true
		result.Datastores = append(result.Datastores, store)
	}
	disks, err := readLocalImportDisks(ctx)
	if err != nil {
		return LocalDatastoreInventory{}, err
	}
	for _, disk := range disks {
		if !registered[disk.candidate.UUID] {
			if disk.candidate.Parent == "" {
				for _, raw := range candidates.Disks {
					if raw.Device == disk.candidate.Device && raw.Blocked == "signature" {
						ref := raw.ZFSPoolDiskRef
						disk.candidate.ReformatDisk = &ref
					}
				}
			}
			result.Importable = append(result.Importable, disk.candidate)
		}
	}
	return result, nil
}

func localDatastoreDefinitions() ([]localDatastoreDefinition, error) {
	items, err := os.ReadDir(localDatastoreConfig)
	if err != nil {
		return nil, err
	}
	definitions := make([]localDatastoreDefinition, 0, len(items))
	for _, item := range items {
		name, ok := strings.CutSuffix(item.Name(), ".json")
		if !ok {
			continue
		}
		definition, err := readLocalDatastore(localDatastoreConfig, name)
		if err != nil {
			return nil, err
		}
		definitions = append(definitions, definition)
	}
	return definitions, nil
}

func lockLocalDatastores() (func(), error) {
	directory, err := os.Open(localDatastoreConfig)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(directory.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		directory.Close()
		return nil, errors.Join(ErrLocalDatastoreUnconfirmed, err)
	}
	return func() { directory.Close() }, nil
}

// DetachLocalDatastore removes only the managed mount definition. The filesystem
// and its UUID are preserved on the physical disk.
func DetachLocalDatastore(ctx context.Context, name, uuid string) error {
	if !localDatastoreName.MatchString(name) || !localDatastoreUUID.MatchString(uuid) || !LocalDatastoreReady() {
		return ErrLocalDatastoreUnsupported
	}
	unlock, err := lockLocalDatastores()
	if err != nil {
		return err
	}
	defer unlock()
	current, err := readLocalDatastore(localDatastoreConfig, name)
	if errors.Is(err, os.ErrNotExist) {
		if err := verifyUncoveredDatastorePath(name); err != nil {
			return err
		}
		return localDatastoreSystemctl(ctx, "daemon-reload")
	}
	if err != nil || current.Source.UUID != uuid {
		return errors.Join(ErrLocalDatastoreDiskChanged, err)
	}
	unlockISO, err := lockLocalISOStore(uuid, unix.LOCK_EX)
	if err != nil {
		return err
	}
	defer unlockISO()
	if !localDatastoreMounted(current) {
		if err := verifyUncoveredDatastorePath(name); err != nil {
			return err
		}
		if err := localDatastoreSystemctl(ctx, "start", localDatastoreUnit(name)); err != nil || !localDatastoreMounted(current) {
			return errors.Join(ErrLocalDatastoreUnconfirmed, err)
		}
	}
	if err := VerifyLocalDatastoreSource(ctx, name); err != nil {
		return err
	}
	if err := checkEmptyLocalDatastore(current); err != nil {
		return err
	}
	if err := localDatastoreSystemctl(ctx, "stop", localDatastoreUnit(name)); err != nil {
		return errors.Join(ErrLocalDatastoreInUse, err)
	}
	if err := verifyUncoveredDatastorePath(name); err != nil {
		return err
	}
	config := filepath.Join(localDatastoreConfig, name+".json")
	if err := os.Remove(config); err != nil {
		return err
	}
	if err := syncLocalDatastoreConfig(); err != nil {
		return err
	}
	return localDatastoreSystemctl(ctx, "daemon-reload")
}

func checkEmptyLocalDatastore(definition localDatastoreDefinition) error {
	root, err := openVerifiedISODataMount(definition)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := root.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == localISOStoreDirectory {
			if err := verifyEmptyLocalISOStore(root, definition.Source.UUID); err != nil {
				return errors.Join(ErrLocalDatastoreInUse, err)
			}
			continue
		}
		if !entry.IsDir() || (entry.Name() != "lost+found" && entry.Name() != ".bbhyper-vm-data-disks" && entry.Name() != LocalVMSystemDirectory) {
			return ErrLocalDatastoreInUse
		}
		child, err := openISOChild(root, entry.Name())
		if err != nil {
			return ErrLocalDatastoreInUse
		}
		_, err = child.Readdirnames(1)
		child.Close()
		if !errors.Is(err, io.EOF) {
			return ErrLocalDatastoreInUse
		}
	}
	return nil
}

func localDatastoreUnit(name string) string {
	return `mnt-bbhyper\x2dbackup\x2dvolumes-` + strings.ReplaceAll(name, "-", `\x2d`) + ".mount"
}

func localDatastoreSystemctl(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "/usr/bin/systemctl", args...)
	cmd.WaitDelay = time.Second
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl %v: %w: %s", args, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func readLocalDatastore(dir, name string) (localDatastoreDefinition, error) {
	if !localDatastoreName.MatchString(name) {
		return localDatastoreDefinition{}, ErrLocalDatastoreUnconfirmed
	}
	f, err := os.OpenFile(filepath.Join(dir, name+".json"), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return localDatastoreDefinition{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 || info.Mode().Perm() != 0600 {
		return localDatastoreDefinition{}, ErrLocalDatastoreUnconfirmed
	}
	var result localDatastoreDefinition
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || json.Unmarshal(data, &result) != nil || result.Name != name || !result.Source.Valid() ||
		(result.OperationID != "" && !localDatastoreUUID.MatchString(result.OperationID)) {
		return localDatastoreDefinition{}, ErrLocalDatastoreUnconfirmed
	}
	return result, nil
}

func saveLocalDatastore(definition localDatastoreDefinition) error {
	tmp, err := os.CreateTemp(localDatastoreConfig, ".datastore-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(definition)
	err = errors.Join(err, tmp.Sync(), tmp.Close())
	if err != nil {
		return err
	}
	target := filepath.Join(localDatastoreConfig, definition.Name+".json")
	if err := unix.Renameat2(unix.AT_FDCWD, tmp.Name(), unix.AT_FDCWD, target, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	return syncLocalDatastoreConfig()
}

func syncLocalDatastoreConfig() error {
	directory, err := os.Open(localDatastoreConfig)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func verifyUncoveredDatastorePath(name string) error {
	path := filepath.Join(localDatastoreRoot, name)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() {
		return ErrLocalDatastoreDiskChanged
	}
	var parent, target unix.Stat_t
	if unix.Stat(localDatastoreRoot, &parent) != nil || unix.Lstat(path, &target) != nil ||
		parent.Dev != target.Dev {
		return ErrLocalDatastoreDiskChanged
	}
	children, err := os.ReadDir(path)
	if err != nil || len(children) != 0 {
		return ErrLocalDatastoreDiskChanged
	}
	return nil
}

func localDatastoreMounted(definition localDatastoreDefinition) bool {
	var block, mount, parent unix.Stat_t
	return unix.Stat(definition.Source.mountDevice(), &block) == nil && block.Mode&unix.S_IFMT == unix.S_IFBLK &&
		unix.Lstat(filepath.Join(localDatastoreRoot, definition.Name), &mount) == nil && mount.Mode&unix.S_IFMT == unix.S_IFDIR &&
		unix.Stat(localDatastoreRoot, &parent) == nil && mount.Dev != parent.Dev && mount.Dev == block.Rdev
}

// VerifyLocalDatastoreSource runs before each automatic mount so that a drive
// replacement at the same device path cannot acquire an existing datastore name.
func VerifyLocalDatastoreSource(ctx context.Context, name string) error {
	definition, err := readLocalDatastore(localDatastoreConfig, name)
	if err != nil {
		return err
	}
	source := definition.Source.mountDevice()
	info, err := waitLocalDatastoreDevice(ctx, source)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeDevice == 0 || info.Mode()&os.ModeCharDevice != 0 {
		return ErrLocalDatastoreDiskChanged
	}
	flags := os.O_RDONLY | unix.O_NONBLOCK
	if !localDatastoreMounted(definition) {
		flags |= unix.O_EXCL
	}
	device, err := os.OpenFile(source, flags, 0)
	if err != nil {
		return err
	}
	defer device.Close()
	opened, err := device.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return ErrLocalDatastoreDiskChanged
	}
	var block unix.Stat_t
	if err := unix.Fstat(int(device.Fd()), &block); err != nil || block.Mode&unix.S_IFMT != unix.S_IFBLK ||
		!probeLocalFilesystem(ctx, device, definition.Source) {
		return ErrLocalDatastoreDiskChanged
	}
	if definition.Source.ByID == "" {
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(probe, "blkid", "-c", "/dev/null", "-t", "UUID="+definition.Source.UUID, "-o", "device")
		cmd.WaitDelay = time.Second
		output, err := cmd.Output()
		if err != nil {
			return errors.Join(ErrLocalDatastoreDiskChanged, err)
		}
		paths := strings.Fields(string(output))
		if len(paths) != 1 || !zfsKernelDevice.MatchString(paths[0]) {
			return ErrLocalDatastoreDiskChanged
		}
		matching, err := os.Stat(paths[0])
		if err != nil || !os.SameFile(opened, matching) {
			return ErrLocalDatastoreDiskChanged
		}
	}
	current, err := os.Stat(source)
	if err != nil || !os.SameFile(info, current) {
		return ErrLocalDatastoreDiskChanged
	}
	return nil
}

func waitLocalDatastoreDevice(ctx context.Context, byID string) (os.FileInfo, error) {
	wait, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		info, err := os.Stat(byID)
		if !errors.Is(err, os.ErrNotExist) {
			return info, err
		}
		select {
		case <-wait.Done():
			return nil, errors.Join(ErrLocalDatastoreDiskChanged, wait.Err())
		case <-ticker.C:
		}
	}
}

// GenerateLocalDatastoreUnits runs in systemd's generator context at boot and
// on daemon reload. Invalid definitions never generate a mount.
func GenerateLocalDatastoreUnits(destination string) error {
	if destination != "/run/systemd/generator" {
		return ErrLocalDatastoreUnsupported
	}
	items, err := os.ReadDir(localDatastoreConfig)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	wanted := filepath.Join(destination, "local-fs.target.wants")
	for _, item := range items {
		name, ok := strings.CutSuffix(item.Name(), ".json")
		if !ok {
			continue
		}
		definition, err := readLocalDatastore(localDatastoreConfig, name)
		if err != nil {
			// A damaged record must remain inspectable without blocking other mounts.
			fmt.Fprintln(os.Stderr, item.Name(), err)
			continue
		}
		check := "bbh-local-datastore-check@" + name + ".service"
		body := fmt.Sprintf("[Unit]\nDescription=BBHyper local datastore %s\nRequires=%s\nAfter=%s\nBefore=bbh-init.service\nJobTimeoutSec=30s\n\n"+
			"[Mount]\nWhat=%s\nWhere=%s\nType=%s\nOptions=nosuid,nodev,noexec\nDirectoryMode=0700\n",
			name, check, check, definition.Source.mountDevice(), filepath.Join(localDatastoreRoot, name), definition.Source.filesystemType())
		unit := localDatastoreUnit(name)
		path := filepath.Join(destination, unit)
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			return err
		}
		if err := os.MkdirAll(wanted, 0755); err != nil {
			return err
		}
		if err := os.Symlink("../"+unit, filepath.Join(wanted, unit)); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := generateLocalISOStoreUnits(destination, wanted, definition); err != nil {
			return err
		}
	}
	return nil
}

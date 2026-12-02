package update

import (
	"archive/tar"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"runtime"
	"slices"
	"strings"

	"github.com/klauspost/compress/zstd"
)

const (
	maxNodePackage     = 2<<30 - 1
	maxExpandedPackage = 4 << 30
	maxPackageEntries  = 32768
	versionPath        = "etc/bbhyper/version"
	webPath            = "usr/share/bbhyper/web"
)

type NodeUpdatePlan struct {
	ID               string           `json:"id"`
	PlanID           string           `json:"planId"`
	Manifest         Manifest         `json:"manifest"`
	InstalledVersion string           `json:"installedVersion"`
	Files            []NodeUpdateFile `json:"files"`
}

type NodeUpdateFile struct {
	Path   string         `json:"path"`
	Size   int64          `json:"size"`
	SHA256 string         `json:"sha256"`
	Mode   os.FileMode    `json:"mode"`
	Action string         `json:"action"`
	Before *NodeFileState `json:"before,omitempty"`
}

type NodeFileState struct {
	Size   int64       `json:"size"`
	SHA256 string      `json:"sha256"`
	Mode   os.FileMode `json:"mode"`
	UID    uint32      `json:"uid"`
	GID    uint32      `json:"gid"`
}

// PlanNodeUpdate re-verifies a signed update against the target installation.
// It only reads the target filesystem. The compressed bytes are copied into a
// private temporary file to keep the verified input stable during inspection.
func PlanNodeUpdate(ctx context.Context, source, system *os.Root, channel string, keys []ed25519.PublicKey) (NodeUpdatePlan, error) {
	return planNodeUpdate(ctx, source, system, channel, keys, nil)
}

func planNodeUpdate(ctx context.Context, source, system *os.Root, channel string, keys []ed25519.PublicKey, stage *os.Root) (NodeUpdatePlan, error) {
	if err := ctx.Err(); err != nil {
		return NodeUpdatePlan{}, err
	}
	release, err := readSignedUpdate(source, keys)
	if err != nil {
		return NodeUpdatePlan{}, err
	}
	installed, err := readNodeVersion(system, release.manifest)
	if err != nil {
		return NodeUpdatePlan{}, err
	}
	policy := Policy{InstalledVersion: installed, Channel: channel}
	if err := policy.check(release.manifest); err != nil {
		return NodeUpdatePlan{}, err
	}
	archive, err := snapshotNodePackage(ctx, source, release.packageAsset())
	if err != nil {
		return NodeUpdatePlan{}, err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	files, err := inspectNodeArchive(ctx, archive, system, release.manifest.Version, stage)
	if err != nil {
		return NodeUpdatePlan{}, fmt.Errorf("inspect update package: %w", err)
	}
	plan := NodeUpdatePlan{ID: release.id(), Manifest: release.manifest, InstalledVersion: installed, Files: files}
	plan.PlanID, err = nodePlanID(plan)
	if err != nil {
		return NodeUpdatePlan{}, err
	}
	if stage != nil {
		if err := saveNodeRelease(ctx, stage, release, archive); err != nil {
			return NodeUpdatePlan{}, err
		}
	}
	return plan, nil
}

func nodePlanID(plan NodeUpdatePlan) (string, error) {
	plan.PlanID = ""
	data, err := json.Marshal(plan)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

func readNodeVersion(system *os.Root, manifest Manifest) (string, error) {
	if err := requireNodePlatform(system, manifest.Architecture, manifest.Debian); err != nil {
		return "", err
	}
	versionData, err := readMetadata(system, versionPath, 256)
	if err != nil {
		return "", fmt.Errorf("read node version: %w", err)
	}
	return ParseInstalledVersion(versionData)
}

func requireNodePlatform(system *os.Root, architecture, debian string) error {
	if runtime.GOARCH != architecture {
		return errors.New("update architecture does not match the node")
	}
	// Debian owns this file and /etc/os-release normally points here.
	osRelease, err := readMetadata(system, "usr/lib/os-release", 4096)
	if err != nil {
		return fmt.Errorf("read node OS release: %w", err)
	}
	fields := map[string]string{}
	for line := range strings.SplitSeq(string(osRelease), "\n") {
		name, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if found && (name == "ID" || name == "VERSION_CODENAME") {
			if _, present := fields[name]; present {
				return errors.New("node OS release contains duplicate identity fields")
			}
			fields[name] = strings.Trim(value, `"'`)
		}
	}
	if fields["ID"] != "debian" || fields["VERSION_CODENAME"] != debian {
		return errors.New("update Debian release does not match the node")
	}
	return nil
}

func ParseInstalledVersion(data []byte) (string, error) {
	value, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "BBHyper ")
	if !ok || !ValidVersion(value) {
		return "", errors.New("invalid /etc/bbhyper/version")
	}
	return value, nil
}

func snapshotNodePackage(ctx context.Context, source *os.Root, expected Asset) (*os.File, error) {
	archive, err := os.CreateTemp("", ".bbhyper-node-package-*")
	if err != nil {
		return nil, err
	}
	if err := copyVerifiedNodePackage(ctx, source, expected, archive); err != nil {
		archive.Close()
		os.Remove(archive.Name())
		return nil, err
	}
	return archive, nil
}

func copyVerifiedNodePackage(ctx context.Context, source *os.Root, expected Asset, archive *os.File) error {
	if expected.Size > maxNodePackage {
		return errors.New("update archive exceeds the node package size limit")
	}
	file, info, err := openRegular(source, Package)
	if err != nil {
		return err
	}
	defer file.Close()
	if info.Size() != expected.Size {
		return errors.New("update package size differs from the signed manifest")
	}
	hash := sha256.New()
	reader := contextReader{ctx: ctx, reader: file}
	count, err := io.Copy(io.MultiWriter(archive, hash), io.LimitReader(reader, expected.Size+1))
	if err != nil {
		return err
	}
	if count != expected.Size || hex.EncodeToString(hash.Sum(nil)) != expected.SHA256 {
		return errors.New("update package differs from the signed manifest")
	}
	_, err = archive.Seek(0, io.SeekStart)
	return err
}

func inspectNodeArchive(ctx context.Context, archive io.Reader, system *os.Root, target string, stage *os.Root) ([]NodeUpdateFile, error) {
	decoder, err := zstd.NewReader(archive, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(64<<20), zstd.WithDecoderMaxMemory(128<<20))
	if err != nil {
		return nil, err
	}
	defer decoder.Close()
	decoded := &io.LimitedReader{R: contextReader{ctx: ctx, reader: decoder}, N: maxExpandedPackage + 1}
	tarReader := tar.NewReader(decoded)
	entries := map[string]bool{}
	files := []NodeUpdateFile{}
	var backupBytes int64
	for {
		remaining := decoded.N
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			if remaining-decoded.N < 1024 {
				return nil, errors.New("update archive does not have a complete end marker")
			}
			break
		}
		if err != nil {
			return nil, err
		}
		if len(entries) >= maxPackageEntries {
			return nil, errors.New("too many entries in the update archive")
		}
		name, directory, err := nodeEntry(header)
		if err != nil {
			return nil, err
		}
		if _, duplicate := entries[name]; duplicate {
			return nil, fmt.Errorf("duplicate update path %q", name)
		}
		entries[name] = directory
		if directory {
			if system == nil {
				continue
			}
			info, err := system.Lstat(name)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			if err == nil && !info.IsDir() {
				return nil, fmt.Errorf("node path %q is not a directory", name)
			}
			continue
		}
		file, err := inspectNodeFile(ctx, tarReader, system, name, target, header, stage, maxExpandedPackage-backupBytes)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
		if file.Before != nil {
			backupBytes += file.Before.Size
		}
	}
	if _, err := io.Copy(tarPadding{}, decoded); err != nil {
		return nil, err
	}
	if decoded.N == 0 {
		return nil, errors.New("expanded update archive exceeds the node size limit")
	}
	for name := range entries {
		if name != "." && !entries[path.Dir(name)] {
			return nil, fmt.Errorf("update archive omits the parent directory for %q", name)
		}
	}
	for _, name := range []string{versionPath, webPath + "/index.html", "usr/lib/bbhyper/bbhyper", "usr/lib/bbhyper/bbhyper-agent", "usr/lib/bbhyper/bbhyper-compute", "usr/lib/bbhyper/bbhyper-release"} {
		if directory, exists := entries[name]; !exists || directory {
			return nil, fmt.Errorf("update archive does not contain required file %q", name)
		}
	}
	slices.SortFunc(files, func(a, b NodeUpdateFile) int { return strings.Compare(a.Path, b.Path) })
	return files, nil
}

// GNU tar pads to a block boundary after the end marker. Drain that padding to
// finish validating the Zstandard stream and reject any appended archive data.
type tarPadding struct{}

func (tarPadding) Write(data []byte) (int, error) {
	for i, b := range data {
		if b != 0 {
			return i, errors.New("nonzero data after the update archive")
		}
	}
	return len(data), nil
}

func nodeEntry(header *tar.Header) (string, bool, error) {
	name := strings.TrimPrefix(header.Name, "./")
	name = strings.TrimSuffix(name, "/")
	if name == "" && header.Name == "./" {
		name = "."
	}
	if name == "" || name != path.Clean(name) || name == ".." || strings.HasPrefix(name, "../") ||
		path.IsAbs(name) || strings.ContainsAny(name, "\\:\x00\r\n\t") || len(name) > 1024 || header.Uid != 0 || header.Gid != 0 {
		return "", false, fmt.Errorf("invalid update entry %q", header.Name)
	}
	directory := header.Typeflag == tar.TypeDir
	if directory && header.Mode == 0755 && header.Size == 0 && nodeDirectory(name) {
		return name, true, nil
	}
	mode, _, allowed := nodeFileType(name)
	if header.Typeflag == tar.TypeReg && !strings.HasSuffix(header.Name, "/") && allowed && header.Mode == mode && header.Size > 0 {
		return name, false, nil
	}
	return "", false, fmt.Errorf("unsupported update entry %q", header.Name)
}

func nodeDirectory(name string) bool {
	switch name {
	case ".", "etc", "etc/bbhyper", "etc/modules-load.d", "etc/systemd", "etc/systemd/system", "etc/tmpfiles.d",
		"etc/systemd/system/postgresql@17-main.service.d", "usr", "usr/lib", "usr/lib/bbhyper",
		"usr/share", "usr/share/bbhyper", webPath:
		return true
	}
	return strings.HasPrefix(name, webPath+"/")
}

func nodeFileType(name string) (mode int64, localConfig bool, allowed bool) {
	switch name {
	case versionPath:
		return 0644, false, true
	case "etc/modules-load.d/bbhyper-network.conf", "etc/systemd/system/postgresql@17-main.service.d/bbh-init.conf",
		"etc/systemd/system/bbh-agent.service", "etc/systemd/system/bbh-manager.service", "etc/systemd/system/bbh-web.service",
		"etc/systemd/system/bbh-state.service", "etc/systemd/system/bbh-init.service", "etc/systemd/system/bbh-db-init.service",
		"etc/systemd/system/bbh-console.service", "etc/systemd/system/bbhyper-vm@.service", "etc/systemd/system/bbhyper-container@.service",
		"etc/systemd/system/bbhyper-container-job@.service", "etc/systemd/system/bbhyper-vm-import@.service",
		"etc/systemd/system/bbhyper-vm-export@.service",
		"etc/tmpfiles.d/bbhyper-disk-import.conf", "etc/bbhyper/nginx.conf", "etc/bbhyper/proxy.conf", "etc/bbhyper/redis.conf":
		return 0644, true, true
	case "usr/lib/bbhyper/bbhyper", "usr/lib/bbhyper/bbhyper-agent", "usr/lib/bbhyper/bbhyper-compute",
		"usr/lib/bbhyper/bbhyper-release", "usr/lib/bbhyper/bbhyper-init", "usr/lib/bbhyper/bbhyper-db-init", "usr/lib/bbhyper/bbhyper-console":
		return 0755, false, true
	}
	return 0644, false, strings.HasPrefix(name, webPath+"/")
}

func inspectNodeFile(ctx context.Context, content io.Reader, system *os.Root, name, target string, header *tar.Header, stage *os.Root, backupLimit int64) (NodeUpdateFile, error) {
	mode, _, _ := nodeFileType(name)
	if name == versionPath {
		if header.Size > 256 {
			return NodeUpdateFile{}, errors.New("package version record is too large")
		}
		version, err := io.ReadAll(content)
		if err != nil {
			return NodeUpdateFile{}, err
		}
		if string(version) != "BBHyper "+target+"\n" {
			return NodeUpdateFile{}, errors.New("package version record differs from the signed manifest")
		}
		content = strings.NewReader(string(version))
	}
	checksum, err := captureNodeFile(content, header.Size, stage, nodeSnapshotPath("after", name))
	if err != nil {
		return NodeUpdateFile{}, fmt.Errorf("read package file %q: %w", name, err)
	}
	result := NodeUpdateFile{Path: name, Size: header.Size, SHA256: checksum, Mode: os.FileMode(mode), Action: "add"}
	if system == nil {
		return result, nil
	}
	before, err := inspectInstalledFile(ctx, system, name, stage, backupLimit)
	if err != nil {
		return NodeUpdateFile{}, err
	}
	result.Before = before
	result.Action = nodeFileAction(result)
	return result, nil
}

func nodeFileAction(file NodeUpdateFile) string {
	before := file.Before
	if before == nil {
		return "add"
	}
	if before.SHA256 == file.SHA256 && (runtime.GOOS == "windows" || (before.Mode == file.Mode && before.UID == 0 && before.GID == 0)) {
		return "keep"
	}
	if _, localConfig, _ := nodeFileType(file.Path); localConfig {
		return "review-config"
	}
	return "replace"
}

func inspectInstalledFile(ctx context.Context, root *os.Root, name string, stage *os.Root, maxSize int64) (*NodeFileState, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("node path %q is not a regular file", name)
	}
	if info.Size() > maxSize {
		return nil, errors.New("installed files exceed the update backup size limit")
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return nil, fmt.Errorf("node file %q changed while opening", name)
	}
	checksum, err := captureNodeFile(contextReader{ctx: ctx, reader: file}, info.Size(), stage, nodeSnapshotPath("before", name))
	if err != nil {
		return nil, fmt.Errorf("capture node file %q: %w", name, err)
	}
	after, err := root.Lstat(name)
	uid, gid := nodeOwner(info)
	if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() || info.Mode() != after.Mode() || !info.ModTime().Equal(after.ModTime()) {
		return nil, fmt.Errorf("node file %q changed during capture", name)
	}
	if afterUID, afterGID := nodeOwner(after); uid != afterUID || gid != afterGID {
		return nil, fmt.Errorf("node file %q changed owner during capture", name)
	}
	return &NodeFileState{Size: info.Size(), SHA256: checksum, Mode: info.Mode(), UID: uid, GID: gid}, nil
}

func captureNodeFile(content io.Reader, expectedSize int64, stage *os.Root, name string) (string, error) {
	reader := &io.LimitedReader{R: content, N: expectedSize + 1}
	hash := sha256.New()
	var err error
	if stage == nil {
		_, err = io.Copy(hash, reader)
	} else {
		err = writeSyncedFile(stage, name, io.TeeReader(reader, hash))
	}
	if err != nil {
		return "", err
	}
	if reader.N != 1 {
		return "", errors.New("file size changed during update capture")
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

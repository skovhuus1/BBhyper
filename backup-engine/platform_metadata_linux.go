//go:build linux

package backup

import (
	"archive/tar"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"filippo.io/age"
	"golang.org/x/sys/unix"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/storage-engine"
)

const (
	platformMetadataVersion = 1
	platformMetadataHeader  = "bbhyper-platform-metadata.json"
	platformMetadataEnd     = "bbhyper-platform-metadata-end.json"
	platformFilePrefix      = "node/"
	platformDatabasePrefix  = "database/"
	platformDatabaseChunk   = 1 << 20
	platformDatabaseFile    = "management.pgcustom"
)

var (
	ErrPlatformMetadataIntegrity = errors.New("invalid or unverified BBHyper platform metadata backup")
	platformMetadataRoots        = []string{
		"etc/bbhyper-agent",
		"etc/bbhyper/backup-only",
		"etc/bbhyper/backup-repositories",
		"etc/bbhyper/compute-only",
		"etc/bbhyper/fencing",
		"etc/bbhyper/iso-stores.json",
		"etc/bbhyper/management-address",
		"etc/bbhyper/management-join.json",
		"etc/bbhyper/manager.env",
		"etc/bbhyper/metadata-backup.json",
		"etc/bbhyper/networks",
		"etc/bbhyper/ownership",
		"etc/bbhyper/quorum",
		"etc/bbhyper/quorum-admin",
		"etc/bbhyper/quorum-only",
		"etc/bbhyper/update-keys",
		"etc/bbhyper/version",
		"etc/bbhyper/vms",
		"etc/hostid",
		"etc/systemd/network",
		"etc/zfs/zpool.cache",
		"var/lib/bbhyper/credentials",
	}
)

type PlatformMetadataHeader struct {
	Format          int    `json:"format"`
	Node            string `json:"node"`
	PlatformVersion string `json:"platformVersion"`
	Database        bool   `json:"database"`
	Quorum          bool   `json:"quorum,omitempty"`
}

type PlatformMetadataReceipt struct {
	PlatformMetadataHeader
	SHA256        string `json:"sha256"`
	Files         int    `json:"files"`
	DatabaseBytes int64  `json:"databaseBytes"`
	QuorumBytes   int64  `json:"quorumBytes,omitempty"`
}

type platformMetadataContents struct {
	Files         int   `json:"files"`
	DatabaseBytes int64 `json:"databaseBytes"`
	QuorumBytes   int64 `json:"quorumBytes,omitempty"`
}

func (header PlatformMetadataHeader) valid() bool {
	format := platformMetadataVersion
	if header.Quorum {
		format = platformQuorumVersion
	}
	return header.Format == format && ValidID(header.Node) &&
		strings.HasPrefix(header.PlatformVersion, "BBHyper ") && len(header.PlatformVersion) <= 128 &&
		!strings.ContainsAny(header.PlatformVersion, "\r\n\x00")
}

// CapturePlatformMetadata creates an encrypted archive without writing a plaintext database export.
func CapturePlatformMetadata(ctx context.Context, output string, recipient age.Recipient) (PlatformMetadataReceipt, error) {
	header, dump, err := localPlatformMetadataSource(ctx)
	if err != nil {
		return PlatformMetadataReceipt{}, err
	}
	return capturePlatformMetadata(ctx, "/", output, header, recipient, dump)
}

func localPlatformMetadataSource(ctx context.Context) (PlatformMetadataHeader, func(io.Writer) error, error) {
	header, err := platformMetadataHeaderForRoot("/")
	if err != nil || !header.Database {
		return header, nil, err
	}
	return header, func(output io.Writer) error {
		command := exec.CommandContext(ctx, "/usr/sbin/runuser", "-u", "bbhyper", "--",
			"/usr/bin/pg_dump", "--format=custom", "--no-password",
			"--dbname=postgresql:///bbhyper?host=/var/run/postgresql&user=bbhyper")
		command.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
		command.Stdout = output
		if err := command.Run(); err != nil {
			return fmt.Errorf("export the management database: %w", err)
		}
		return nil
	}, nil
}

func platformMetadataHeaderForRoot(root string) (PlatformMetadataHeader, error) {
	node, err := os.ReadFile(filepath.Join(root, "etc/bbhyper-agent/agent-id"))
	if err != nil {
		return PlatformMetadataHeader{}, err
	}
	version, err := os.ReadFile(filepath.Join(root, "etc/bbhyper/version"))
	if err != nil {
		return PlatformMetadataHeader{}, err
	}
	header := PlatformMetadataHeader{Format: platformMetadataVersion, Node: strings.TrimSpace(string(node)),
		PlatformVersion: strings.TrimSpace(string(version)), Database: true}
	for _, role := range []string{"compute-only", "backup-only", "quorum-only"} {
		if _, err := os.Lstat(filepath.Join(root, "etc/bbhyper", role)); err == nil {
			header.Database = false
		} else if !errors.Is(err, os.ErrNotExist) {
			return PlatformMetadataHeader{}, err
		}
	}
	if admin, err := os.Lstat(filepath.Join(root, "etc/bbhyper/quorum-admin")); err == nil {
		if !admin.IsDir() {
			return PlatformMetadataHeader{}, ErrPlatformMetadataIntegrity
		}
		header.Quorum, header.Format = true, platformQuorumVersion
	} else if !errors.Is(err, os.ErrNotExist) {
		return PlatformMetadataHeader{}, err
	}
	return header, nil
}

func capturePlatformMetadata(ctx context.Context, root, output string, header PlatformMetadataHeader,
	recipient age.Recipient, dump func(io.Writer) error) (PlatformMetadataReceipt, error) {
	if !filepath.IsAbs(output) {
		return PlatformMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(output))
	if err != nil {
		return PlatformMetadataReceipt{}, err
	}
	output = filepath.Join(dir, filepath.Base(output))
	relative, err := filepath.Rel(root, output)
	if err != nil || allowedPlatformPath(relative) {
		return PlatformMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	target, err := os.CreateTemp(dir, ".bbh-metadata-backup-*")
	if err != nil {
		return PlatformMetadataReceipt{}, err
	}
	defer os.Remove(target.Name())
	defer target.Close()

	receipt, err := writeEncryptedPlatformFile(ctx, target, root, header, recipient, dump)
	if err != nil {
		return PlatformMetadataReceipt{}, err
	}
	if err := target.Sync(); err != nil {
		return PlatformMetadataReceipt{}, err
	}
	if err := target.Close(); err != nil {
		return PlatformMetadataReceipt{}, err
	}
	if err := publishPlatformMetadata(target.Name(), output); err != nil {
		return PlatformMetadataReceipt{}, err
	}
	return receipt, nil
}

func writeEncryptedPlatformFile(ctx context.Context, target io.Writer, root string, header PlatformMetadataHeader,
	recipient age.Recipient, dump func(io.Writer) error) (PlatformMetadataReceipt, error) {
	if !header.valid() || recipient == nil || header.Database != (dump != nil) {
		return PlatformMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	digest := sha256.New()
	contents, err := writePlatformMetadata(ctx, io.MultiWriter(target, digest), root, header, recipient, dump)
	if err != nil {
		return PlatformMetadataReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return PlatformMetadataReceipt{}, err
	}
	return PlatformMetadataReceipt{PlatformMetadataHeader: header, SHA256: hex.EncodeToString(digest.Sum(nil)),
		Files: contents.Files, DatabaseBytes: contents.DatabaseBytes, QuorumBytes: contents.QuorumBytes}, nil
}

func publishPlatformMetadata(staged, output string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, staged, unix.AT_FDCWD, output, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	parent, err := os.Open(filepath.Dir(output))
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func writePlatformMetadata(ctx context.Context, output io.Writer, root string, header PlatformMetadataHeader,
	recipient age.Recipient, dump func(io.Writer) error) (platformMetadataContents, error) {
	encrypted, err := age.Encrypt(output, recipient)
	if err != nil {
		return platformMetadataContents{}, err
	}
	archive := tar.NewWriter(encrypted)
	if err := writePlatformJSON(archive, platformMetadataHeader, header); err != nil {
		return platformMetadataContents{}, err
	}
	files, err := writePlatformFiles(ctx, archive, root, header)
	if err != nil {
		return platformMetadataContents{}, err
	}
	result := platformMetadataContents{Files: files}
	if dump != nil {
		result.DatabaseBytes, err = writePlatformStream(archive, platformDatabasePrefix, dump)
		if err != nil {
			return platformMetadataContents{}, err
		}
	}
	if header.Quorum {
		digest := newPlatformQuorumDigest()
		result.QuorumBytes, err = writePlatformStream(archive, platformQuorumPrefix, func(output io.Writer) error {
			return cluster.WriteHostQuorumSnapshot(ctx, filepath.Join(root, "etc/bbhyper"), header.Node, io.MultiWriter(output, digest))
		})
		if err != nil {
			return platformMetadataContents{}, err
		}
		if !digest.valid() {
			return platformMetadataContents{}, ErrPlatformMetadataIntegrity
		}
	}
	if err := writePlatformJSON(archive, platformMetadataEnd, result); err != nil {
		return platformMetadataContents{}, err
	}
	if err := archive.Close(); err != nil {
		return platformMetadataContents{}, err
	}
	return result, encrypted.Close()
}

func writePlatformJSON(archive *tar.Writer, name string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := writeOffsiteHeader(archive, name, int64(len(encoded))); err != nil {
		return err
	}
	_, err = archive.Write(encoded)
	return err
}

func writePlatformStream(archive *tar.Writer, prefix string, dump func(io.Writer) error) (int64, error) {
	chunks := platformStreamWriter{archive: archive, prefix: prefix}
	stream := bufio.NewWriterSize(&chunks, platformDatabaseChunk)
	if err := dump(stream); err != nil {
		return 0, err
	}
	if err := stream.Flush(); err != nil {
		return 0, err
	}
	if chunks.bytes == 0 {
		return 0, ErrPlatformMetadataIntegrity
	}
	return chunks.bytes, nil
}

type platformStreamWriter struct {
	archive *tar.Writer
	prefix  string
	index   int
	bytes   int64
}

func (writer *platformStreamWriter) Write(data []byte) (int, error) {
	total := 0
	for len(data) > 0 {
		chunk := data[:min(len(data), platformDatabaseChunk)]
		if err := writeOffsiteHeader(writer.archive, writer.prefix+strconv.Itoa(writer.index), int64(len(chunk))); err != nil {
			return total, err
		}
		written, err := writer.archive.Write(chunk)
		total += written
		writer.bytes += int64(written)
		if err != nil {
			return total, err
		}
		writer.index++
		data = data[written:]
	}
	return total, nil
}

func writePlatformFiles(ctx context.Context, archive *tar.Writer, root string, header PlatformMetadataHeader) (int, error) {
	directory, err := os.Open(root)
	if err != nil {
		return 0, err
	}
	defer directory.Close()
	const nodeIDPath = "etc/bbhyper-agent/agent-id"
	const versionPath = "etc/bbhyper/version"
	required := map[string]string{nodeIDPath: header.Node, versionPath: header.PlatformVersion}
	count := 0
	for _, name := range platformMetadataRoots {
		err := filepath.WalkDir(filepath.Join(root, name), func(file string, entry os.DirEntry, err error) error {
			if file == filepath.Join(root, name) && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if entry.IsDir() || !entry.Type().IsRegular() {
				return nil
			}
			entryName, err := filepath.Rel(root, file)
			if err != nil {
				return err
			}
			if err := writePlatformFile(ctx, archive, directory, entryName, required[entryName]); err != nil {
				return fmt.Errorf("capture %s: %w", entryName, err)
			}
			delete(required, entryName)
			count++
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	if len(required) != 0 {
		return 0, ErrPlatformMetadataIntegrity
	}
	return count, nil
}

func openPlatformFile(directory *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat2(int(directory.Fd()), name, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NONBLOCK,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func writePlatformFile(ctx context.Context, archive *tar.Writer, directory *os.File, name, expected string) error {
	file, err := openPlatformFile(directory, name)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrPlatformMetadataIntegrity
	}
	var before unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &before); err != nil {
		return err
	}
	if !allowedPlatformPath(name) || before.Size != info.Size() {
		return ErrPlatformMetadataIntegrity
	}
	var input io.Reader = io.NewSectionReader(file, 0, info.Size())
	if expected != "" {
		if info.Size() > 1024 {
			return ErrPlatformMetadataIntegrity
		}
		raw, err := io.ReadAll(input)
		if err != nil || strings.TrimSpace(string(raw)) != expected {
			return errors.Join(ErrPlatformMetadataIntegrity, err)
		}
		input = strings.NewReader(string(raw))
	}
	header := &tar.Header{Name: platformFilePrefix + name, Typeflag: tar.TypeReg, Size: info.Size(),
		Mode: int64(before.Mode & 07777), Uid: int(before.Uid), Gid: int(before.Gid)}
	if id, ok := platformVMDefinitionID(name); ok {
		identity := platformLocalVMIdentity(ctx, directory, id)
		if identity != "" {
			header.PAXRecords = map[string]string{platformLocalDiskPAX: identity}
		}
	}
	if err := archive.WriteHeader(header); err != nil {
		return err
	}
	if written, err := Copy(ctx, archive, input); err != nil || written != info.Size() {
		return errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	current, err := openPlatformFile(directory, name)
	if err != nil {
		return err
	}
	defer current.Close()
	var after unix.Stat_t
	if err := unix.Fstat(int(current.Fd()), &after); err != nil {
		return err
	}
	if before.Dev != after.Dev || before.Ino != after.Ino || before.Size != after.Size ||
		before.Mtim != after.Mtim || before.Ctim != after.Ctim {
		return fmt.Errorf("%w: file changed during backup", ErrPlatformMetadataIntegrity)
	}
	return nil
}

const platformLocalDiskPAX = "BBHyper.local-disk-identity"

func platformVMDefinitionID(name string) (string, bool) {
	file, underVMs := strings.CutPrefix(name, "etc/bbhyper/vms/")
	id, hasSuffix := strings.CutSuffix(file, ".json")
	return id, underVMs && hasSuffix && ValidID(id)
}

// A missing or unreadable local disk must not prevent preserving the node's
// configuration. Recovery will require a verified disk identity before apply.
func platformLocalVMIdentity(ctx context.Context, root *os.File, vmID string) string {
	statePath := filepath.Join(root.Name(), "var/lib")
	state, err := os.OpenRoot(statePath)
	if err != nil {
		return ""
	}
	defer state.Close()
	directory, err := storage.ManagedVMStateDirectory(state, statePath, vmID)
	if err != nil || directory == "" {
		return ""
	}
	disk, err := openPlatformFile(root, filepath.Join("var/lib", directory, "disk.qcow2"))
	if err != nil {
		return ""
	}
	defer disk.Close()
	identity, _ := storage.LocalDiskIdentity(ctx, disk)
	return identity
}

func allowedPlatformPath(name string) bool {
	if !filepath.IsLocal(name) || name == "." || name != path.Clean(name) || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	for _, root := range platformMetadataRoots {
		if name == root || strings.HasPrefix(name, root+"/") {
			return true
		}
	}
	return false
}

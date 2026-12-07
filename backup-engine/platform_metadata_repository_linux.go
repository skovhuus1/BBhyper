//go:build linux

package backup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"

	"filippo.io/age"
	"golang.org/x/sys/unix"
)

const (
	platformMetadataShelf  = "platform-metadata"
	platformMetadataBundle = "metadata.age"
	platformMetadataRecord = "receipt.json"
)

type RepositoryMetadataReceipt struct {
	PlatformMetadataReceipt
	Generation string    `json:"generation"`
	Repository string    `json:"repository"`
	Recipient  string    `json:"recipient"`
	CapturedAt time.Time `json:"capturedAt"`
}

func (receipt RepositoryMetadataReceipt) validFor(repository, generation string) bool {
	return receipt.PlatformMetadataHeader.valid() && receipt.Generation == generation && receipt.Repository == repository &&
		receipt.Recipient != "" && !receipt.CapturedAt.IsZero() && receipt.Files >= 2 && receipt.DatabaseBytes >= 0 &&
		receipt.Database == (receipt.DatabaseBytes > 0) && ((receipt.Quorum && validPlatformQuorumSize(receipt.QuorumBytes)) ||
		(!receipt.Quorum && receipt.QuorumBytes == 0)) && digestPattern.MatchString(receipt.SHA256)
}

func CaptureRegisteredPlatformMetadata(ctx context.Context, repositoryID, generation string,
	recipient *age.X25519Recipient) (RepositoryMetadataReceipt, error) {
	header, dump, err := localPlatformMetadataSource(ctx)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	return captureRegisteredPlatformMetadata(ctx, repositoryID, generation, header, recipient, dump)
}

func CaptureScheduledPlatformMetadata(ctx context.Context, repository string, recipient *age.X25519Recipient, now time.Time) (RepositoryMetadataReceipt, error) {
	header, dump, err := localPlatformMetadataSource(ctx)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if recipient == nil {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	generation := scheduledPlatformMetadataID(header, repository, recipient.String(), now)
	return captureRegisteredPlatformMetadata(ctx, repository, generation, header, recipient, dump)
}

func scheduledPlatformMetadataID(header PlatformMetadataHeader, repository, recipient string, now time.Time) string {
	namespace := "bbhyper-platform-backup-v1"
	if header.Quorum {
		namespace = "bbhyper-platform-backup-v2"
	}
	digest := sha256.Sum256([]byte(namespace + "\x00" + header.Node + "\x00" + repository + "\x00" + recipient + "\x00" + now.UTC().Format(time.DateOnly)))
	digest[6] = digest[6]&0x0f | 0x80
	digest[8] = digest[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", digest[:4], digest[4:6], digest[6:8], digest[8:10], digest[10:16])
}

type registeredPlatformMetadataTarget struct {
	local   *Repository
	mounted *mountedRepository
}

func openRegisteredPlatformMetadataTarget(ctx context.Context, config, id string) (registeredPlatformMetadataTarget, error) {
	var target registeredPlatformMetadataTarget
	if !ValidID(id) {
		return target, ErrManagedRepository
	}
	registry, err := openDirectory(config)
	if err != nil {
		return target, err
	}
	defer registry.Close()

	profile, err := readManagedRepository(registry.root, id)
	switch {
	case err == nil:
		target.local, err = profile.open()
	case errors.Is(err, os.ErrNotExist):
		target.mounted, err = openMountedPlatformMetadataTarget(ctx, registry.root, id, false)
	}
	return target, err
}

func (target registeredPlatformMetadataTarget) close() {
	if target.mounted != nil {
		target.mounted.close()
	} else {
		target.local.Close()
	}
}

func ValidateRegisteredPlatformMetadataTarget(ctx context.Context, id string) error {
	target, err := openRegisteredPlatformMetadataTarget(ctx, ManagedRepositoriesDir, id)
	if err != nil {
		return err
	}
	defer target.close()
	if target.mounted != nil {
		return target.mounted.checkDestination()
	}
	return nil
}

func captureRegisteredPlatformMetadata(ctx context.Context, repositoryID, generation string, header PlatformMetadataHeader,
	recipient *age.X25519Recipient, dump func(io.Writer) error) (RepositoryMetadataReceipt, error) {
	return captureConfiguredPlatformMetadata(ctx, ManagedRepositoriesDir, "/", repositoryID, generation, header, recipient, dump)
}

func captureConfiguredPlatformMetadata(ctx context.Context, config, source, repositoryID, generation string, header PlatformMetadataHeader,
	recipient *age.X25519Recipient, dump func(io.Writer) error) (RepositoryMetadataReceipt, error) {
	target, err := openRegisteredPlatformMetadataTarget(ctx, config, repositoryID)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer target.close()
	if target.mounted != nil {
		return target.mounted.capturePlatformMetadata(source, generation, header, recipient, dump)
	}
	return target.local.capturePlatformMetadata(ctx, source, repositoryID, generation, header, recipient, dump)
}

func copyVerifiedPlatformMetadata(ctx context.Context, input io.Reader, size int64, digest string, output io.Writer) error {
	if size <= 0 || size == math.MaxInt64 {
		return ErrPlatformMetadataIntegrity
	}
	hash := sha256.New()
	count, err := Copy(ctx, io.MultiWriter(output, hash), io.LimitReader(input, size+1))
	if err != nil {
		return err
	}
	if count != size || hex.EncodeToString(hash.Sum(nil)) != digest {
		return ErrPlatformMetadataIntegrity
	}
	return nil
}

func publishFetchedPlatformMetadata(ctx context.Context, output string, copyArchive func(io.Writer) error) error {
	target, err := os.CreateTemp(filepath.Dir(output), ".bbh-metadata-download-*")
	if err != nil {
		return err
	}
	defer os.Remove(target.Name())
	defer target.Close()

	if err := copyArchive(target); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := target.Sync(); err != nil {
		return err
	}
	if err := target.Close(); err != nil {
		return err
	}
	return publishPlatformMetadata(target.Name(), output)
}

func (r *Repository) capturePlatformMetadata(ctx context.Context, source, repositoryID, generation string,
	header PlatformMetadataHeader, recipient *age.X25519Recipient, dump func(io.Writer) error) (RepositoryMetadataReceipt, error) {
	if !ValidID(repositoryID) || !ValidID(generation) || !header.valid() || recipient == nil || header.Database != (dump != nil) {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	lock, err := r.lock(unix.LOCK_EX)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer lock.Close()
	link := fmt.Sprintf("/proc/self/fd/%d", r.dir.Fd())
	repositoryPath, err := os.Readlink(link)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	relative, err := filepath.Rel(source, filepath.Join(repositoryPath, platformMetadataShelf))
	if err != nil || allowedPlatformPath(relative) {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}

	if err := r.root.Mkdir(platformMetadataShelf, 0700); err == nil {
		if err := r.dir.Sync(); err != nil {
			return RepositoryMetadataReceipt{}, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return RepositoryMetadataReceipt{}, err
	}
	shelf, dir, err := openPlatformRepositoryDirectory(r.root, platformMetadataShelf)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer dir.Close()
	defer shelf.Close()

	if _, err := shelf.Lstat(generation); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return RepositoryMetadataReceipt{}, err
		}
		receipt, err := readPlatformRepositoryGeneration(ctx, shelf, repositoryID, generation, header.Node, recipient.String())
		if err == nil && receipt.Quorum != header.Quorum {
			return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
		}
		return receipt, err
	}
	capacity, err := r.capacityLimit()
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	remaining := uint64(0)
	if capacity != 0 {
		used, err := storedBackupBytes(ctx, r.root)
		if err != nil {
			return RepositoryMetadataReceipt{}, err
		}
		if used >= capacity {
			return RepositoryMetadataReceipt{}, ErrRepositoryCapacity
		}
		remaining = capacity - used
	}
	name := ".partial-" + generation + "-" + rand.Text()
	if err := shelf.Mkdir(name, 0700); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer shelf.RemoveAll(name)
	stage, stageDir, err := openPlatformRepositoryDirectory(shelf, name)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer stage.Close()
	defer stageDir.Close()

	receipt := RepositoryMetadataReceipt{
		Repository: repositoryID, Generation: generation, Recipient: recipient.String(), CapturedAt: time.Now().UTC(),
	}
	receipt.PlatformMetadataReceipt, remaining, err =
		writePlatformRepositoryArchive(ctx, stage, source, header, recipient, dump, capacity, remaining)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if capacity != 0 && uint64(len(raw)) > remaining {
		return RepositoryMetadataReceipt{}, ErrRepositoryCapacity
	}
	if err := writeMetadata(stage, platformMetadataRecord, raw); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if err := stageDir.Sync(); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	fd := int(dir.Fd())
	if err := unix.Renameat2(fd, name, fd, generation, unix.RENAME_NOREPLACE); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if err := dir.Sync(); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	return receipt, nil
}

func openPlatformRepositoryDirectory(parent *os.Root, name string) (*os.Root, *os.File, error) {
	file, err := parent.OpenFile(name, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, err
	}
	if _, err := privateStat(file, unix.S_IFDIR); err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	root, err := os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", file.Fd()))
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	return root, file, nil
}

func writePlatformRepositoryArchive(ctx context.Context, stage *os.Root, source string, header PlatformMetadataHeader,
	recipient *age.X25519Recipient, dump func(io.Writer) error, capacity, remaining uint64) (PlatformMetadataReceipt, uint64, error) {
	file, err := stage.OpenFile(platformMetadataBundle, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return PlatformMetadataReceipt{}, 0, err
	}
	defer file.Close()
	writer := &platformRepositoryWriter{out: file, limited: capacity != 0, remaining: remaining}
	receipt, err := writeEncryptedPlatformFile(ctx, writer, source, header, recipient, dump)
	if err != nil {
		return PlatformMetadataReceipt{}, 0, err
	}
	if err := file.Sync(); err != nil {
		return PlatformMetadataReceipt{}, 0, err
	}
	return receipt, writer.remaining, file.Close()
}

type platformRepositoryWriter struct {
	out       io.Writer
	limited   bool
	remaining uint64
}

func (writer *platformRepositoryWriter) Write(data []byte) (int, error) {
	if writer.limited && uint64(len(data)) > writer.remaining {
		return 0, ErrRepositoryCapacity
	}
	n, err := writer.out.Write(data)
	if writer.limited {
		writer.remaining -= uint64(n)
	}
	return n, err
}

func readPlatformRepositoryGeneration(ctx context.Context, shelf *os.Root, repositoryID, generation, node,
	recipient string) (RepositoryMetadataReceipt, error) {
	root, dir, err := openPlatformRepositoryDirectory(shelf, generation)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer root.Close()
	defer dir.Close()
	raw, err := readMetadata(root, platformMetadataRecord, 4096)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	var receipt RepositoryMetadataReceipt
	if json.Unmarshal(raw, &receipt) != nil || !receipt.validFor(repositoryID, generation) ||
		receipt.Node != node || receipt.Recipient != recipient {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	file, err := root.OpenFile(platformMetadataBundle, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer file.Close()
	check, err := fingerprint(ctx, file, platformMetadataBundle)
	if err != nil || check.SHA256 != receipt.SHA256 {
		return RepositoryMetadataReceipt{}, errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	return receipt, nil
}

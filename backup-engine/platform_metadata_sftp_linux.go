//go:build linux

package backup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"time"

	"filippo.io/age"
)

const platformSFTPGenerationPrefix = "bbhyper-platform-metadata-"

type sftpPlatformMetadataReceipt struct {
	RepositoryMetadataReceipt
	ArchiveBytes int64 `json:"archiveBytes"`
}

func ValidateSFTPPlatformMetadataTarget(ctx context.Context, repository string) error {
	remote, err := openSFTPPlatformMetadataTarget(ctx, ManagedRepositoriesDir, repository)
	if err != nil {
		return err
	}
	defer remote.close()
	return remote.checkDestination()
}

// CaptureSFTPPlatformMetadata writes an encrypted backup to the registered SFTP
// endpoint. The scheduler passes an empty ID to select the node's daily generation.
func CaptureSFTPPlatformMetadata(ctx context.Context, repository, generation string,
	recipient *age.X25519Recipient) (RepositoryMetadataReceipt, error) {
	header, dump, err := localPlatformMetadataSource(ctx)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if recipient == nil {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	if generation == "" {
		generation = scheduledPlatformMetadataID(header.Node, repository, recipient.String(), time.Now())
	}
	return captureSFTPPlatformMetadata(ctx, ManagedRepositoriesDir, "/", repository, generation, header, recipient, dump)
}

func captureSFTPPlatformMetadata(ctx context.Context, config, source, repository, generation string,
	header PlatformMetadataHeader, recipient *age.X25519Recipient, dump func(io.Writer) error) (RepositoryMetadataReceipt, error) {
	if !ValidID(repository) || !ValidID(generation) || !header.valid() || recipient == nil || header.Database != (dump != nil) {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	remote, err := openSFTPPlatformMetadataTarget(ctx, config, repository)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer remote.close()
	return remote.capturePlatformMetadata(source, generation, header, recipient, dump)
}

func openSFTPPlatformMetadataTarget(ctx context.Context, config, repository string) (*sftpRepository, error) {
	registry, err := openDirectory(config)
	if err != nil {
		return nil, err
	}
	defer registry.Close()
	profile, err := loadSFTPProfile(registry.root, repository)
	if err != nil {
		return nil, err
	}
	remote, err := connectSFTPRepository(ctx, profile)
	if err != nil {
		return nil, err
	}
	if err := remote.checkMarker(false); err != nil {
		remote.close()
		return nil, err
	}
	return remote, nil
}

func (r *sftpRepository) capturePlatformMetadata(source, generation string, header PlatformMetadataHeader,
	recipient *age.X25519Recipient, dump func(io.Writer) error) (RepositoryMetadataReceipt, error) {
	leaf := platformSFTPGenerationPrefix + generation
	final := path.Join(r.profile.RemotePath, leaf)
	receipt, err := r.replayPlatformMetadata(generation, header.Node, recipient.String())
	if err == nil {
		return receipt, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return RepositoryMetadataReceipt{}, err
	}
	if err := r.checkDestination(); err != nil {
		return RepositoryMetadataReceipt{}, err
	}

	staging := path.Join(r.profile.RemotePath, ".partial-"+leaf+"-"+rand.Text())
	if err := r.client.Mkdir(staging); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer func() {
		_ = r.client.Remove(path.Join(staging, platformMetadataBundle))
		_ = r.client.Remove(path.Join(staging, platformMetadataRecord))
		_ = r.client.RemoveDirectory(staging)
	}()
	if err := r.client.Chmod(staging, 0700); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	created := RepositoryMetadataReceipt{
		Generation: generation, Repository: r.profile.ID, Recipient: recipient.String(), CapturedAt: time.Now().UTC(),
	}
	archive := path.Join(staging, platformMetadataBundle)
	if created.PlatformMetadataReceipt, err = r.writePlatformMetadataArchive(archive, source, header, recipient, dump); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	info, err := r.client.Lstat(archive)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	stored := sftpPlatformMetadataReceipt{RepositoryMetadataReceipt: created, ArchiveBytes: info.Size()}
	if err := r.copyVerifiedPlatformMetadata(archive, stored, io.Discard); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if err := r.writePrivatePlatformMetadataFile(path.Join(staging, platformMetadataRecord), func(output io.Writer) error {
		_, err := output.Write(encoded)
		return err
	}); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if err := r.ctx.Err(); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if err := r.client.Rename(staging, final); err != nil {
		replayed, replayError := r.replayPlatformMetadata(generation, header.Node, recipient.String())
		if replayError != nil {
			return RepositoryMetadataReceipt{}, errors.Join(err, replayError)
		}
		return replayed, nil
	}
	return created, nil
}

func (r *sftpRepository) writePlatformMetadataArchive(filename, source string, header PlatformMetadataHeader,
	recipient *age.X25519Recipient, dump func(io.Writer) error) (PlatformMetadataReceipt, error) {
	var receipt PlatformMetadataReceipt
	err := r.writePrivatePlatformMetadataFile(filename, func(output io.Writer) error {
		var err error
		receipt, err = writeEncryptedPlatformFile(r.ctx, output, source, header, recipient, dump)
		return err
	})
	return receipt, err
}

func (r *sftpRepository) writePrivatePlatformMetadataFile(name string, write func(io.Writer) error) error {
	file, err := r.client.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := r.client.Chmod(name, 0600); err != nil {
		return err
	}
	if err := write(sftpWriter{r, file}); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	return file.Close()
}

func (r *sftpRepository) replayPlatformMetadata(generation, node, recipient string) (RepositoryMetadataReceipt, error) {
	folder, receipt, err := r.readSFTPPlatformMetadataReceipt(generation)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if receipt.Node != node || receipt.Recipient != recipient {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	if err := r.copyVerifiedPlatformMetadata(path.Join(folder, platformMetadataBundle), receipt, io.Discard); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	return receipt.RepositoryMetadataReceipt, nil
}

func (r *sftpRepository) readSFTPPlatformMetadataReceipt(generation string) (string, sftpPlatformMetadataReceipt, error) {
	var receipt sftpPlatformMetadataReceipt
	if !ValidID(generation) {
		return "", receipt, ErrPlatformMetadataIntegrity
	}
	folder := path.Join(r.profile.RemotePath, platformSFTPGenerationPrefix+generation)
	info, err := r.client.Lstat(folder)
	if err != nil {
		return "", receipt, err
	}
	if !info.IsDir() {
		return "", receipt, ErrPlatformMetadataIntegrity
	}
	filename := path.Join(folder, platformMetadataRecord)
	info, err = r.client.Lstat(filename)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", receipt, ErrPlatformMetadataIntegrity
		}
		return "", receipt, err
	}
	if !info.Mode().IsRegular() {
		return "", receipt, ErrPlatformMetadataIntegrity
	}
	file, err := r.client.Open(filename)
	if err != nil {
		return "", receipt, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return "", receipt, err
	}
	if len(raw) > 4096 || json.Unmarshal(raw, &receipt) != nil || !receipt.validFor(r.profile.ID, generation) ||
		receipt.ArchiveBytes <= 0 || receipt.ArchiveBytes == math.MaxInt64 {
		return "", sftpPlatformMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	return folder, receipt, nil
}

func (r *sftpRepository) copyVerifiedPlatformMetadata(filename string, receipt sftpPlatformMetadataReceipt, output io.Writer) error {
	info, err := r.client.Lstat(filename)
	if err != nil {
		return errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	if !info.Mode().IsRegular() || info.Size() != receipt.ArchiveBytes || info.Size() <= 0 || info.Size() == math.MaxInt64 {
		return ErrPlatformMetadataIntegrity
	}
	file, err := r.client.Open(filename)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	count, err := Copy(r.ctx, io.MultiWriter(output, hash), io.LimitReader(file, receipt.ArchiveBytes+1))
	if err != nil {
		return err
	}
	if count != receipt.ArchiveBytes || hex.EncodeToString(hash.Sum(nil)) != receipt.SHA256 {
		return ErrPlatformMetadataIntegrity
	}
	return nil
}

// FetchSFTPPlatformMetadata verifies and publishes the encrypted archive locally.
// The private age identity can stay on a machine dedicated to recovery.
func FetchSFTPPlatformMetadata(ctx context.Context, repository, generation, digest, output string) (RepositoryMetadataReceipt, error) {
	return fetchSFTPPlatformMetadata(ctx, ManagedRepositoriesDir, repository, generation, digest, output)
}

func fetchSFTPPlatformMetadata(ctx context.Context, config, repository, generation, digest, output string) (RepositoryMetadataReceipt, error) {
	if !ValidID(repository) || !ValidID(generation) || !digestPattern.MatchString(digest) || !filepath.IsAbs(output) {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	remote, err := openSFTPPlatformMetadataTarget(ctx, config, repository)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer remote.close()
	folder, receipt, err := remote.readSFTPPlatformMetadataReceipt(generation)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if receipt.SHA256 != digest {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	target, err := os.CreateTemp(filepath.Dir(output), ".bbh-metadata-download-*")
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer os.Remove(target.Name())
	defer target.Close()
	if err := remote.copyVerifiedPlatformMetadata(path.Join(folder, platformMetadataBundle), receipt, target); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if err := target.Sync(); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if err := target.Close(); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if err := publishPlatformMetadata(target.Name(), output); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	return receipt.RepositoryMetadataReceipt, nil
}

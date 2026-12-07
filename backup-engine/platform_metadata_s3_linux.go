//go:build linux

package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"

	"filippo.io/age"
)

const s3PlatformMetadataPrefix = "platform-metadata/"

type s3PlatformMetadataIndex struct {
	RepositoryMetadataReceipt
	Archive       s3ArchiveRef `json:"archive"`
	ArchiveBytes  int64        `json:"archiveBytes"`
	RetainedUntil time.Time    `json:"retainedUntil,omitzero"`
}

type platformMetadataByteCount int64

func (count *platformMetadataByteCount) Write(p []byte) (int, error) {
	*count += platformMetadataByteCount(len(p))
	return len(p), nil
}

func ValidateS3PlatformMetadataTarget(ctx context.Context, repository string) error {
	remote, err := openS3PlatformMetadataTarget(ctx, ManagedRepositoriesDir, repository)
	if err != nil {
		return err
	}
	defer remote.close()
	if err := remote.checkDestination(); err != nil {
		return err
	}
	if remote.profile.ImmutableDays != 0 {
		_, err = remote.immutableDeadline()
	}
	return err
}

func CaptureS3PlatformMetadata(ctx context.Context, repository, generation string,
	recipient *age.X25519Recipient) (RepositoryMetadataReceipt, error) {
	header, dump, err := localPlatformMetadataSource(ctx)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if recipient == nil {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	if generation == "" {
		generation = scheduledPlatformMetadataID(header, repository, recipient.String(), time.Now())
	}
	return captureS3PlatformMetadata(ctx, ManagedRepositoriesDir, "/", repository, generation, header, recipient, dump)
}

func captureS3PlatformMetadata(ctx context.Context, config, source, repository, generation string,
	header PlatformMetadataHeader, recipient *age.X25519Recipient, dump func(io.Writer) error) (RepositoryMetadataReceipt, error) {
	if !ValidID(repository) || !ValidID(generation) || !header.valid() || recipient == nil || header.Database != (dump != nil) {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	remote, err := openS3PlatformMetadataTarget(ctx, config, repository)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer remote.close()
	index, err := remote.capturePlatformMetadata(source, generation, header, recipient, dump)
	return index.RepositoryMetadataReceipt, err
}

func openS3PlatformMetadataTarget(ctx context.Context, config, repository string) (*s3Repository, error) {
	if !ValidID(repository) {
		return nil, ErrPlatformMetadataIntegrity
	}
	registry, err := openDirectory(config)
	if err != nil {
		return nil, err
	}
	defer registry.Close()
	profile, err := loadS3Profile(registry.root, repository)
	if err != nil {
		return nil, err
	}
	remote, err := connectS3Repository(ctx, profile)
	if err != nil {
		return nil, err
	}
	if err := remote.checkMarker(false); err != nil {
		remote.close()
		return nil, err
	}
	return remote, nil
}

func (r *s3Repository) capturePlatformMetadata(source, generation string, header PlatformMetadataHeader,
	recipient *age.X25519Recipient, dump func(io.Writer) error) (s3PlatformMetadataIndex, error) {
	replay := func() (s3PlatformMetadataIndex, error) {
		index, err := r.readPlatformMetadataIndex(generation, "")
		if err != nil {
			return s3PlatformMetadataIndex{}, err
		}
		if index.Node != header.Node || index.Quorum != header.Quorum || index.Recipient != recipient.String() {
			return s3PlatformMetadataIndex{}, ErrPlatformMetadataIntegrity
		}
		if err := r.copyPlatformMetadataArchive(index, io.Discard); err != nil {
			return s3PlatformMetadataIndex{}, err
		}
		return index, nil
	}
	if exists, err := replay(); !errors.Is(err, os.ErrNotExist) {
		return exists, err
	}
	if err := r.checkDestination(); err != nil {
		return s3PlatformMetadataIndex{}, err
	}
	until, err := r.platformMetadataRetention()
	if err != nil {
		return s3PlatformMetadataIndex{}, err
	}

	var nonce [16]byte
	rand.Read(nonce[:])
	id := hex.EncodeToString(nonce[:])
	index := s3PlatformMetadataIndex{RepositoryMetadataReceipt: RepositoryMetadataReceipt{
		Repository: r.profile.ID, Generation: generation, Recipient: recipient.String(), CapturedAt: time.Now().UTC(),
	}, RetainedUntil: until}
	var count platformMetadataByteCount
	ref, err := r.uploadArchive(id, 0, func(output io.Writer) error {
		receipt, err := writeEncryptedPlatformFile(r.ctx, io.MultiWriter(output, &count), source, header, recipient, dump)
		index.PlatformMetadataReceipt = receipt
		return err
	})
	if err != nil {
		return s3PlatformMetadataIndex{}, err
	}
	removeArchive := true
	defer func() {
		if removeArchive {
			r.removeS3Object(r.archiveKey(id), ref.VersionID)
		}
	}()
	index.Archive, index.ArchiveBytes = ref, int64(count)
	if err := r.copyPlatformMetadataArchive(index, io.Discard); err != nil {
		return s3PlatformMetadataIndex{}, err
	}

	key := r.base + s3PlatformMetadataPrefix + generation
	encoded, err := json.Marshal(index)
	if err != nil {
		return s3PlatformMetadataIndex{}, err
	}
	if !until.IsZero() {
		removeArchive = false
		if _, err := r.ensureImmutableVersion(r.archiveKey(id), ref.VersionID, until); err != nil {
			return s3PlatformMetadataIndex{}, err
		}
	}

	// A lost response can follow a committed index. Once publication has
	// started, remove the archive only when a different winner is verified.
	removeArchive = false
	published, err := r.putSmallRetained(key, encoded, until)
	if err == nil {
		if !until.IsZero() {
			if _, err := r.confirmImmutableVersion(key, published.VersionID, until); err != nil {
				return s3PlatformMetadataIndex{}, err
			}
		}
		return index, nil
	}
	winner, lookupErr := replay()
	if lookupErr == nil {
		removeArchive = until.IsZero() && winner.Archive.ArchiveID != id
		return winner, nil
	}
	return s3PlatformMetadataIndex{}, errors.Join(err, lookupErr)
}

func (r *s3Repository) platformMetadataRetention() (time.Time, error) {
	if r.profile.ImmutableDays == 0 {
		return time.Time{}, nil
	}
	until, err := r.immutableDeadline()
	if err != nil {
		return time.Time{}, err
	}
	key := r.base + "repository"
	version, err := r.matchingMarkerVersion(key, []byte(r.profile.ID+"\n"))
	if err != nil {
		return time.Time{}, err
	}
	if _, err := r.ensureImmutableVersion(key, version, until); err != nil {
		return time.Time{}, err
	}
	return until, nil
}

func (r *s3Repository) readPlatformMetadataIndex(generation, digest string) (s3PlatformMetadataIndex, error) {
	key := r.base + s3PlatformMetadataPrefix + generation
	read := func(version s3ArchiveRef) (s3PlatformMetadataIndex, error) {
		var index s3PlatformMetadataIndex
		data, err := r.readSmall(key, version, 8192)
		if err != nil {
			if errors.Is(err, ErrIntegrity) || errors.Is(err, os.ErrExist) {
				err = errors.Join(ErrPlatformMetadataIntegrity, err)
			}
			return index, err
		}
		if json.Unmarshal(data, &index) != nil || !index.validFor(r.profile.ID, generation) ||
			!index.Archive.valid() || index.ArchiveBytes <= 0 || index.ArchiveBytes == math.MaxInt64 ||
			(digest != "" && index.SHA256 != digest) {
			return s3PlatformMetadataIndex{}, ErrPlatformMetadataIntegrity
		}
		return index, nil
	}
	if r.profile.ImmutableDays == 0 {
		return read(s3ArchiveRef{})
	}

	versions, err := r.objectVersions(key)
	if err != nil {
		return s3PlatformMetadataIndex{}, err
	}
	if len(versions) == 0 {
		return s3PlatformMetadataIndex{}, os.ErrNotExist
	}
	// A new version or delete marker cannot redirect recovery of a protected generation.
	for i := len(versions) - 1; i >= 0; i-- {
		version := versions[i]
		index, err := read(version)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrPlatformMetadataIntegrity) {
			continue
		}
		if err != nil {
			return s3PlatformMetadataIndex{}, err
		}
		if index.RetainedUntil.IsZero() {
			continue
		}
		if _, err := r.confirmImmutableVersion(key, version.VersionID, index.RetainedUntil); err != nil {
			return s3PlatformMetadataIndex{}, err
		}
		if _, err := r.confirmImmutableVersion(r.archiveKey(index.Archive.ArchiveID), index.Archive.VersionID, index.RetainedUntil); err != nil {
			return s3PlatformMetadataIndex{}, err
		}
		return index, nil
	}
	return s3PlatformMetadataIndex{}, ErrPlatformMetadataIntegrity
}

func (r *s3Repository) copyPlatformMetadataArchive(index s3PlatformMetadataIndex, output io.Writer) error {
	if !index.Archive.valid() {
		return ErrPlatformMetadataIntegrity
	}
	archive, err := r.getObject(r.archiveKey(index.Archive.ArchiveID), index.Archive)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrExist) || errors.Is(err, ErrIntegrity) {
		return ErrPlatformMetadataIntegrity
	}
	if err != nil {
		return err
	}
	defer archive.Close()
	return copyVerifiedPlatformMetadata(r.ctx, archive, index.ArchiveBytes, index.SHA256, output)
}

func FetchS3PlatformMetadata(ctx context.Context, repository, generation, digest, output string) (RepositoryMetadataReceipt, error) {
	return fetchS3PlatformMetadata(ctx, ManagedRepositoriesDir, repository, generation, digest, output)
}

func fetchS3PlatformMetadata(ctx context.Context, config, repository, generation, digest, output string) (RepositoryMetadataReceipt, error) {
	if !ValidID(repository) || !ValidID(generation) || !digestPattern.MatchString(digest) || !filepath.IsAbs(output) {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	remote, err := openS3PlatformMetadataTarget(ctx, config, repository)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer remote.close()
	index, err := remote.readPlatformMetadataIndex(generation, digest)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if err := publishFetchedPlatformMetadata(ctx, output, func(target io.Writer) error {
		return remote.copyPlatformMetadataArchive(index, target)
	}); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	return index.RepositoryMetadataReceipt, nil
}

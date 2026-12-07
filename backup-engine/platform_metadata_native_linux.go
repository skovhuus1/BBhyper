//go:build linux

package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"filippo.io/age"
)

func ValidateNativePlatformMetadataTarget(ctx context.Context, repository string) error {
	remote, err := openNativePlatformMetadataTarget(ctx, ManagedRepositoriesDir, repository)
	if err != nil {
		return err
	}
	defer remote.close()
	return remote.checkDestination()
}

func CaptureNativePlatformMetadata(ctx context.Context, repository, generation string,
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
	return captureNativePlatformMetadata(ctx, ManagedRepositoriesDir, "/", repository, generation, header, recipient, dump)
}

func captureNativePlatformMetadata(ctx context.Context, config, source, repository, generation string,
	header PlatformMetadataHeader, recipient *age.X25519Recipient, dump func(io.Writer) error) (RepositoryMetadataReceipt, error) {
	if !ValidID(repository) || !ValidID(generation) || !header.valid() || recipient == nil || header.Database != (dump != nil) {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	remote, err := openNativePlatformMetadataTarget(ctx, config, repository)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer remote.close()
	return remote.captureNativePlatformMetadata(source, generation, header, recipient, dump)
}

func openNativePlatformMetadataTarget(ctx context.Context, config, repository string) (*webDAVRepository, error) {
	registry, err := openDirectory(config)
	if err != nil {
		return nil, err
	}
	defer registry.Close()
	profile, err := loadWebDAVProfile(registry.root, repository)
	if err != nil {
		return nil, err
	}
	if !profile.Native {
		return nil, ErrNativeBackupNode
	}
	remote, err := connectWebDAVRepository(ctx, profile)
	if err != nil {
		return nil, err
	}
	if err := remote.checkMarker(false); err != nil {
		remote.close()
		return nil, err
	}
	return remote, nil
}

func (r *webDAVRepository) captureNativePlatformMetadata(source, generation string, header PlatformMetadataHeader,
	recipient *age.X25519Recipient, dump func(io.Writer) error) (RepositoryMetadataReceipt, error) {
	name := generation + platformMetadataBundleSuffix
	replay := func() (RepositoryMetadataReceipt, error) {
		receipt, err := r.readNativePlatformMetadata(name, generation, "", io.Discard)
		if err != nil {
			return RepositoryMetadataReceipt{}, err
		}
		if receipt.Node != header.Node || receipt.Quorum != header.Quorum || receipt.Recipient != recipient.String() {
			return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
		}
		return receipt, nil
	}
	if receipt, err := replay(); !errors.Is(err, os.ErrNotExist) {
		return receipt, err
	}
	free, err := r.available()
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if free == nil {
		return RepositoryMetadataReceipt{}, ErrNativeBackupNode
	}
	receipt := RepositoryMetadataReceipt{
		Repository: r.profile.ID, Generation: generation, Recipient: recipient.String(), CapturedAt: time.Now().UTC(),
	}
	err = r.publish(name, "", *free, func(output io.Writer) error {
		var err error
		receipt.PlatformMetadataReceipt, err = writeEncryptedPlatformFile(r.ctx, output, source, header, recipient, dump)
		if err != nil {
			return err
		}
		return writePlatformMetadataBundleReceipt(output, receipt)
	}, func(staging string) error {
		verified, err := r.readNativePlatformMetadata(staging, generation, receipt.SHA256, io.Discard)
		if err != nil {
			return err
		}
		if verified != receipt {
			return ErrPlatformMetadataIntegrity
		}
		return nil
	})
	if err != nil {
		// MOVE may have finished even when its response was interrupted.
		if recovered, replayErr := replay(); replayErr == nil {
			return recovered, nil
		} else if !errors.Is(replayErr, os.ErrNotExist) {
			return RepositoryMetadataReceipt{}, errors.Join(err, replayErr)
		}
		return RepositoryMetadataReceipt{}, err
	}
	return receipt, nil
}

func (r *webDAVRepository) readNativePlatformMetadata(name, generation, digest string, output io.Writer) (RepositoryMetadataReceipt, error) {
	response, err := r.request(r.ctx, http.MethodGet, name, nil, 0, http.Header{"Accept-Encoding": {"identity"}})
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer response.Body.Close()
	if err := readWebDAVStatus(response, http.MethodGet, http.StatusOK); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	length := response.ContentLength
	if length < int64(platformMetadataBundleFooter+2) {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}

	// Keep only enough of the tail to separate the receipt from the ciphertext.
	const maxTail = int64(platformMetadataBundleFooter + platformMetadataReceiptLimit + 1)
	prefixSize := max(int64(0), length-maxTail)
	hash := sha256.New()
	target := io.MultiWriter(output, hash)
	copied, err := Copy(r.ctx, target, io.LimitReader(response.Body, prefixSize))
	if err != nil || copied != prefixSize {
		return RepositoryMetadataReceipt{}, errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	tail := make([]byte, length-prefixSize)
	if _, err := io.ReadFull(response.Body, tail); err != nil {
		return RepositoryMetadataReceipt{}, errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	receipt, end, err := readPlatformMetadataBundleReceipt(bytes.NewReader(tail), int64(len(tail)), r.profile.ID, generation)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if digest != "" && receipt.SHA256 != digest {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	if _, err := target.Write(tail[:end]); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if hex.EncodeToString(hash.Sum(nil)) != receipt.SHA256 {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	return receipt, nil
}

func FetchNativePlatformMetadata(ctx context.Context, repository, generation, digest, output string) (RepositoryMetadataReceipt, error) {
	return fetchNativePlatformMetadata(ctx, ManagedRepositoriesDir, repository, generation, digest, output)
}

func fetchNativePlatformMetadata(ctx context.Context, config, repository, generation, digest, output string) (RepositoryMetadataReceipt, error) {
	if !ValidID(repository) || !ValidID(generation) || !digestPattern.MatchString(digest) || !filepath.IsAbs(output) {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	remote, err := openNativePlatformMetadataTarget(ctx, config, repository)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer remote.close()
	var receipt RepositoryMetadataReceipt
	if err := publishFetchedPlatformMetadata(ctx, output, func(target io.Writer) error {
		var err error
		receipt, err = remote.readNativePlatformMetadata(generation+platformMetadataBundleSuffix, generation, digest, target)
		return err
	}); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	return receipt, nil
}

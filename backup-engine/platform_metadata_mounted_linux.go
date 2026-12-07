//go:build linux

package backup

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"

	"filippo.io/age"
	"golang.org/x/sys/unix"
)

const (
	mountedPlatformMetadataSuffix = ".bbh-metadata"
	mountedPlatformMetadataMagic  = "BBHYPER-METADATA-BUNDLE-V1"
	mountedPlatformMetadataFooter = 4 + len(mountedPlatformMetadataMagic)
	mountedMetadataReceiptLimit   = 4096
)

func openMountedPlatformMetadataTarget(ctx context.Context, registry *os.Root, id string, readOnly bool) (*mountedRepository, error) {
	for _, kind := range mountedRepositoryKinds {
		profile, err := loadMountedProfile(registry, id, kind)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		repository, err := openMountedRepositoryDirectory(ctx, profile, readOnly)
		if err != nil {
			return nil, err
		}
		if err := repository.checkMarker(false); err != nil {
			repository.close()
			return nil, err
		}
		return repository, nil
	}
	return nil, os.ErrNotExist
}

func (r *mountedRepository) capturePlatformMetadata(source, generation string, header PlatformMetadataHeader,
	recipient *age.X25519Recipient, dump func(io.Writer) error) (RepositoryMetadataReceipt, error) {
	if !ValidID(generation) || !header.valid() || recipient == nil || header.Database != (dump != nil) {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	name := generation + mountedPlatformMetadataSuffix
	replay := func() (RepositoryMetadataReceipt, error) {
		return r.verifyPlatformMetadataBundle(name, generation, header.Node, recipient.String())
	}
	if receipt, err := replay(); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return RepositoryMetadataReceipt{}, err
		}
		return receipt, r.syncPublication()
	}
	if err := r.checkDestination(); err != nil {
		return RepositoryMetadataReceipt{}, err
	}

	receipt := RepositoryMetadataReceipt{
		Repository: r.profile.ID, Generation: generation, Recipient: recipient.String(), CapturedAt: time.Now().UTC(),
	}
	err := r.publish(name, "", 0, func(output io.Writer) error {
		var err error
		receipt.PlatformMetadataReceipt, err = writeEncryptedPlatformFile(r.ctx, output, source, header, recipient, dump)
		if err != nil {
			return err
		}
		return writeMountedPlatformMetadataReceipt(output, receipt)
	}, func(staging string) error {
		verified, err := r.verifyPlatformMetadataBundle(staging, generation, header.Node, recipient.String())
		if err != nil {
			return err
		}
		if verified != receipt {
			return ErrPlatformMetadataIntegrity
		}
		return nil
	})
	if err != nil {
		// A server can complete LINK before the client receives its response.
		// Accept a winning file only after checking its receipt and all encrypted bytes.
		if recovered, replayErr := replay(); replayErr == nil {
			return recovered, r.syncPublication()
		} else if !errors.Is(replayErr, os.ErrNotExist) {
			return RepositoryMetadataReceipt{}, errors.Join(err, replayErr)
		}
		return RepositoryMetadataReceipt{}, err
	}
	return receipt, nil
}

// Store the receipt at the end so we can stream ciphertext directly to the
// share and publish one verified file atomically with the repository's LINK.
func writeMountedPlatformMetadataReceipt(output io.Writer, receipt RepositoryMetadataReceipt) error {
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	if len(raw) > mountedMetadataReceiptLimit {
		return ErrPlatformMetadataIntegrity
	}
	var footer [mountedPlatformMetadataFooter]byte
	binary.BigEndian.PutUint32(footer[:4], uint32(len(raw)))
	copy(footer[4:], mountedPlatformMetadataMagic)

	if _, err := output.Write(raw); err != nil {
		return err
	}
	_, err = output.Write(footer[:])
	return err
}

func readMountedPlatformMetadataReceipt(file *os.File, repository, generation string) (RepositoryMetadataReceipt, int64, error) {
	var receipt RepositoryMetadataReceipt
	var info unix.Statx_t
	if err := unix.Statx(int(file.Fd()), "", unix.AT_EMPTY_PATH|unix.AT_STATX_FORCE_SYNC, unix.STATX_SIZE, &info); err != nil {
		return receipt, 0, err
	}
	if info.Mask&unix.STATX_SIZE == 0 || info.Size > math.MaxInt64 {
		return receipt, 0, ErrPlatformMetadataIntegrity
	}
	footerOffset := int64(info.Size) - int64(mountedPlatformMetadataFooter)
	if footerOffset < 2 {
		return receipt, 0, ErrPlatformMetadataIntegrity
	}
	var footer [mountedPlatformMetadataFooter]byte
	if _, err := file.ReadAt(footer[:], footerOffset); err != nil {
		return receipt, 0, errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	size := int64(binary.BigEndian.Uint32(footer[:4]))
	if string(footer[4:]) != mountedPlatformMetadataMagic || size <= 0 ||
		size > mountedMetadataReceiptLimit || size >= footerOffset {
		return receipt, 0, ErrPlatformMetadataIntegrity
	}

	ciphertextBytes := footerOffset - size
	raw := make([]byte, size)
	if _, err := file.ReadAt(raw, ciphertextBytes); err != nil {
		return receipt, 0, errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	if json.Unmarshal(raw, &receipt) != nil || !receipt.validFor(repository, generation) {
		return RepositoryMetadataReceipt{}, 0, ErrPlatformMetadataIntegrity
	}
	return receipt, ciphertextBytes, nil
}

func (r *mountedRepository) verifyPlatformMetadataBundle(name, generation, node, recipient string) (RepositoryMetadataReceipt, error) {
	// Verify the contents on the share even when the client holds cached pages.
	file, err := r.openFileWithFlags(name, unix.O_DIRECT)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer file.Close()
	receipt, size, err := readMountedPlatformMetadataReceipt(file, r.profile.ID, generation)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if receipt.Node != node || receipt.Recipient != recipient {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	if err := copyVerifiedPlatformMetadata(r.ctx, io.NewSectionReader(file, 0, size), size, receipt.SHA256, io.Discard); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	return receipt, nil
}

// FetchMountedPlatformMetadata verifies the registered share and exports a
// standalone encrypted archive using a separately trusted receipt digest.
func FetchMountedPlatformMetadata(ctx context.Context, repository, generation, digest, output string) (RepositoryMetadataReceipt, error) {
	return fetchMountedPlatformMetadata(ctx, ManagedRepositoriesDir, repository, generation, digest, output)
}

func fetchMountedPlatformMetadata(ctx context.Context, config, repository, generation, digest, output string) (RepositoryMetadataReceipt, error) {
	if !ValidID(repository) || !ValidID(generation) || !digestPattern.MatchString(digest) || !filepath.IsAbs(output) {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	registry, err := openDirectory(config)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer registry.Close()
	remote, err := openMountedPlatformMetadataTarget(ctx, registry.root, repository, true)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer remote.close()

	file, err := remote.openFileWithFlags(generation+mountedPlatformMetadataSuffix, unix.O_DIRECT)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	defer file.Close()
	receipt, size, err := readMountedPlatformMetadataReceipt(file, repository, generation)
	if err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	if receipt.SHA256 != digest {
		return RepositoryMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	if err := publishFetchedPlatformMetadata(ctx, output, func(target io.Writer) error {
		return copyVerifiedPlatformMetadata(ctx, io.NewSectionReader(file, 0, size), size, digest, target)
	}); err != nil {
		return RepositoryMetadataReceipt{}, err
	}
	return receipt, nil
}

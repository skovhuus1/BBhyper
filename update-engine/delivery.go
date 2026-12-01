package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
)

const (
	DeliveryMediaType  = "application/vnd.bbhyper.update"
	deliveryPrefixSize = 6
	MaxDeliveryBytes   = maxNodePackage + deliveryPrefixSize + maxManifestSize + maxSignatureSize
)

var (
	ErrDeliveryRejected = errors.New("the node rejected the signed update")
	ErrDeliveryMissing  = errors.New("the update is absent from the local cache")
	ErrDeliverySource   = errors.New("the cached source package could not be verified")
)

// Delivery streams a verified cached update in the agent wire format. The
// first six bytes encode the big-endian manifest and signature lengths. The
// signed metadata precedes the package bytes so a node can reject early.
type Delivery struct {
	io.Reader
	file     *os.File
	ID       string
	Manifest Manifest
	Size     int64
}

func (d *Delivery) Close() error { return d.file.Close() }

func OpenCachedDelivery(ctx context.Context, directory, id, channel string, keys []ed25519.PublicKey) (*Delivery, error) {
	if !ValidChannel(channel) {
		return nil, errors.New("invalid delivery channel")
	}
	result, file, err := openCachedPackage(ctx, directory, id, keys)
	if err != nil {
		if !errors.Is(err, ErrDeliveryMissing) && ctx.Err() == nil {
			return nil, fmt.Errorf("%w: %w", ErrDeliverySource, err)
		}
		return nil, err
	}
	if result.manifest.Channel != channel {
		file.Close()
		return nil, fmt.Errorf("%w: the release is outside the selected channel", ErrDeliverySource)
	}
	var prefix [deliveryPrefixSize]byte
	binary.BigEndian.PutUint32(prefix[:4], uint32(len(result.payload)))
	binary.BigEndian.PutUint16(prefix[4:], uint16(len(result.signature)))
	metadata := io.MultiReader(bytes.NewReader(prefix[:]), bytes.NewReader(result.payload), bytes.NewReader(result.signature))
	return &Delivery{Reader: io.MultiReader(metadata, file), file: file, ID: id, Manifest: result.manifest,
		Size: int64(len(prefix)+len(result.payload)+len(result.signature)) + result.packageAsset().Size}, nil
}

// CachedDeliveryStatus verifies a previously received package under the node's
// current policy, including after a lost response or a restart.
func CachedDeliveryStatus(ctx context.Context, directory, id string, policy Policy, keys []ed25519.PublicKey) (StagedUpdate, error) {
	return cachedDeliveryStatus(ctx, directory, id, keys, func(manifest Manifest) error { return nodeDeliveryPolicy(manifest, policy) })
}

func cachedDeliveryStatus(ctx context.Context, directory, id string, keys []ed25519.PublicKey, policy func(Manifest) error) (StagedUpdate, error) {
	result, file, err := openCachedPackage(ctx, directory, id, keys)
	if err != nil {
		return StagedUpdate{}, err
	}
	defer file.Close()
	if err := policy(result.manifest); err != nil {
		return StagedUpdate{}, err
	}
	return StagedUpdate{ID: id, Manifest: result.manifest, Reused: true}, nil
}

func openCachedPackage(ctx context.Context, directory, id string, keys []ed25519.PublicKey) (signedUpdate, *os.File, error) {
	if err := ctx.Err(); err != nil {
		return signedUpdate{}, nil, err
	}
	staged, err := openCachedUpdateRoot(directory, id)
	if err != nil {
		return signedUpdate{}, nil, err
	}
	defer staged.Close()
	result, err := readSignedUpdate(staged, keys)
	if err != nil {
		return signedUpdate{}, nil, fmt.Errorf("read cached signed update: %w", err)
	}
	if result.id() != id || result.packageAsset().Size > maxNodePackage {
		return signedUpdate{}, nil, errors.New("cached update differs from the requested bounded release")
	}
	file, before, err := openRegular(staged, Package)
	if err != nil {
		return signedUpdate{}, nil, fmt.Errorf("open cached update package: %w", err)
	}
	if err := checkDeliveryFile(ctx, file, before, result.packageAsset()); err != nil {
		file.Close()
		return signedUpdate{}, nil, err
	}
	return result, file, nil
}

func openCachedUpdateRoot(directory, id string) (*os.Root, error) {
	if !ValidID(id) {
		return nil, errors.New("invalid update manifest identifier")
	}
	cache, err := os.OpenRoot(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrDeliveryMissing
	}
	if err != nil {
		return nil, err
	}
	defer cache.Close()
	info, err := cache.Lstat(id)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrDeliveryMissing
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("update cache entry is not a directory")
	}
	return cache.OpenRoot(id)
}

func checkDeliveryFile(ctx context.Context, file *os.File, info os.FileInfo, asset Asset) error {
	if info.Size() != asset.Size {
		return errors.New("cached update package size differs from the signed manifest")
	}
	hash := sha256.New()
	count, err := io.Copy(hash, io.LimitReader(contextReader{ctx: ctx, reader: file}, asset.Size+1))
	if err != nil {
		return err
	}
	if count != asset.Size || hex.EncodeToString(hash.Sum(nil)) != asset.SHA256 {
		return errors.New("cached update package differs from the signed manifest")
	}
	_, err = file.Seek(0, io.SeekStart)
	return err
}

func ReceiveDelivery(ctx context.Context, source io.Reader, length int64, directory, id string, policy Policy, keys []ed25519.PublicKey) (StagedUpdate, error) {
	return receiveDelivery(ctx, source, length, directory, id, keys, func(manifest Manifest) error { return nodeDeliveryPolicy(manifest, policy) })
}

func receiveDelivery(ctx context.Context, source io.Reader, length int64, directory, id string, keys []ed25519.PublicKey, policy func(Manifest) error) (StagedUpdate, error) {
	if !ValidID(id) || length <= deliveryPrefixSize || length > MaxDeliveryBytes {
		return StagedUpdate{}, ErrDeliveryRejected
	}
	reader := contextReader{ctx: ctx, reader: source}
	var prefix [deliveryPrefixSize]byte
	if _, err := io.ReadFull(reader, prefix[:]); err != nil {
		return StagedUpdate{}, err
	}
	manifestLength := int(binary.BigEndian.Uint32(prefix[:4]))
	signatureLength := int(binary.BigEndian.Uint16(prefix[4:]))
	if manifestLength < 1 || manifestLength > maxManifestSize || signatureLength < 1 || signatureLength > maxSignatureSize ||
		int64(len(prefix)+manifestLength+signatureLength) >= length {
		return StagedUpdate{}, ErrDeliveryRejected
	}
	metadata := make([]byte, manifestLength+signatureLength)
	if _, err := io.ReadFull(reader, metadata); err != nil {
		return StagedUpdate{}, err
	}
	release, err := verifySignedUpdate(metadata[:manifestLength], metadata[manifestLength:], keys)
	if err != nil {
		return StagedUpdate{}, fmt.Errorf("%w: %v", ErrDeliveryRejected, err)
	}
	if release.id() != id || release.packageAsset().Size > maxNodePackage || length != int64(len(prefix)+len(metadata))+release.packageAsset().Size {
		return StagedUpdate{}, ErrDeliveryRejected
	}
	if err := policy(release.manifest); err != nil {
		return StagedUpdate{}, err
	}
	return stageVerified(ctx, directory, release, keys, func() (io.ReadCloser, error) { return io.NopCloser(reader), nil })
}

func nodeDeliveryPolicy(manifest Manifest, policy Policy) error {
	if runtime.GOARCH != manifest.Architecture {
		return fmt.Errorf("%w: architecture does not match the node", ErrDeliveryRejected)
	}
	if err := policy.check(manifest); err != nil {
		return fmt.Errorf("%w: %v", ErrDeliveryRejected, err)
	}
	return nil
}

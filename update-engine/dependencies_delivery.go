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
	"path/filepath"
)

type DependencyProfile struct {
	ManifestID string   `json:"manifestId"`
	Packages   []string `json:"packages"`
	Bytes      int64    `json:"bytes"`
}

type DependencyBootstrapResponse struct {
	State   string                  `json:"state"`
	Receipt *DependencyInstallation `json:"receipt,omitempty"`
	Reused  bool                    `json:"reused,omitempty"`
}

type DependencyDelivery struct {
	Profile DependencyProfile
	root    *os.Root
	frame   []byte
	assets  []Asset
}

func (d *DependencyDelivery) Close() error { return d.root.Close() }

func OpenDependencyDelivery(directory, expected string, keys []ed25519.PublicKey) (*DependencyDelivery, error) {
	root, err := os.OpenRoot(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrDeliveryMissing
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDeliverySource, err)
	}
	delivery, err := openDependencyDelivery(root, expected, keys)
	if err != nil {
		root.Close()
		return nil, fmt.Errorf("%w: %w", ErrDeliverySource, err)
	}
	return delivery, nil
}

func openDependencyDelivery(root *os.Root, expected string, keys []ed25519.PublicKey) (*DependencyDelivery, error) {
	manifestBytes, err := readMetadata(root, DependenciesManifestFile, maxDependenciesManifest)
	if err != nil {
		return nil, err
	}
	signature, err := readMetadata(root, DependenciesSignatureFile, maxSignatureSize)
	if err != nil {
		return nil, err
	}
	manifest, id, err := verifyDependencyManifest(manifestBytes, signature, keys, expected)
	if err != nil {
		return nil, err
	}
	var prefix [deliveryPrefixSize]byte
	binary.BigEndian.PutUint32(prefix[:4], uint32(len(manifestBytes)))
	binary.BigEndian.PutUint16(prefix[4:], uint16(len(signature)))
	frame := append(bytes.Clone(prefix[:]), manifestBytes...)
	frame = append(frame, signature...)
	assets := append([]Asset{manifest.Index}, manifest.Archives...)
	size := int64(len(frame))
	for _, entry := range assets {
		size += entry.Size
	}
	return &DependencyDelivery{Profile: DependencyProfile{ManifestID: id, Packages: manifest.Packages, Bytes: size},
		root: root, frame: frame, assets: assets}, nil
}

// Send streams assets in signed manifest order. The receiver verifies each
// asset before publishing it, so a partially transmitted source cannot run.
func (d *DependencyDelivery) Send(ctx context.Context, destination io.Writer) error {
	if _, err := io.Copy(destination, bytes.NewReader(d.frame)); err != nil {
		return err
	}
	for _, asset := range d.assets {
		file, info, err := openRegular(d.root, asset.Name)
		if err != nil {
			return err
		}
		if info.Size() != asset.Size {
			file.Close()
			return ErrDeliverySource
		}
		hash := sha256.New()
		_, err = io.CopyN(io.MultiWriter(destination, hash), contextReader{ctx: ctx, reader: file}, asset.Size)
		file.Close()
		if err != nil {
			return err
		}
		if hex.EncodeToString(hash.Sum(nil)) != asset.SHA256 {
			return ErrDeliverySource
		}
	}
	return nil
}

func OpenCachedDependencies(cache *os.Root, id string) (*os.Root, error) {
	if !ValidID(id) {
		return nil, ErrDeliveryRejected
	}
	return openPreparedNode(cache, "dependencies-"+id)
}

func ReceiveDependencies(ctx context.Context, in io.Reader, cache *os.Root, id string, keys []ed25519.PublicKey) (*os.Root, error) {
	if !ValidID(id) {
		return nil, ErrDeliveryRejected
	}
	reader := contextReader{ctx: ctx, reader: in}
	var prefix [deliveryPrefixSize]byte
	if _, err := io.ReadFull(reader, prefix[:]); err != nil {
		return nil, err
	}
	manifestSize := int(binary.BigEndian.Uint32(prefix[:4]))
	signatureSize := int(binary.BigEndian.Uint16(prefix[4:]))
	if manifestSize == 0 || manifestSize > maxDependenciesManifest || signatureSize == 0 || signatureSize > maxSignatureSize {
		return nil, ErrDeliveryRejected
	}
	frame := make([]byte, manifestSize+signatureSize)
	if _, err := io.ReadFull(reader, frame); err != nil {
		return nil, err
	}
	manifest, _, err := verifyDependencyManifest(frame[:manifestSize], frame[manifestSize:], keys, id)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(cache.Name(), ".dependencies-")
	if err != nil {
		return nil, err
	}
	name := filepath.Base(tmp)
	defer cache.RemoveAll(name)
	stage, err := cache.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	defer stage.Close()
	for file, data := range map[string][]byte{DependenciesManifestFile: frame[:manifestSize], DependenciesSignatureFile: frame[manifestSize:]} {
		if err := writeSyncedFile(stage, file, bytes.NewReader(data)); err != nil {
			return nil, err
		}
	}
	if err := stage.Mkdir("pool", 0700); err != nil {
		return nil, err
	}
	for _, asset := range append([]Asset{manifest.Index}, manifest.Archives...) {
		hash := sha256.New()
		limited := &io.LimitedReader{R: reader, N: asset.Size}
		if err := writeSyncedFile(stage, asset.Name, io.TeeReader(limited, hash)); err != nil {
			return nil, err
		}
		if limited.N != 0 || hex.EncodeToString(hash.Sum(nil)) != asset.SHA256 {
			return nil, ErrDeliveryRejected
		}
	}
	var extra [1]byte
	if n, err := io.ReadFull(reader, extra[:]); n != 0 || !errors.Is(err, io.EOF) {
		return nil, ErrDeliveryRejected
	}
	if err := manifest.validateIndex(stage); err != nil {
		return nil, err
	}
	pool, err := stage.OpenRoot("pool")
	if err != nil {
		return nil, err
	}
	if err := errors.Join(syncDirectory(pool), pool.Close()); err != nil {
		return nil, err
	}
	if err := syncDirectory(stage); err != nil {
		return nil, err
	}
	if err := cache.Rename(name, "dependencies-"+id); err != nil {
		existing, openErr := OpenCachedDependencies(cache, id)
		if openErr == nil {
			return existing, nil
		}
		return nil, err
	}
	if err := syncDirectory(cache); err != nil {
		return nil, err
	}
	return OpenCachedDependencies(cache, id)
}

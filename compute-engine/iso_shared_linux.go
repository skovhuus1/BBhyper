package compute

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"slices"

	"golang.org/x/sys/unix"
)

func ConfiguredISOSharing() bool {
	stores, err := configuredISOStores(ISOStoresFile)
	return err == nil && slices.ContainsFunc(stores, func(store ISOStore) bool { return store.SharedID != "" })
}

func VerifySharedISO(ctx context.Context, request ISOShareRequest) (ISOShareResult, error) {
	stores, err := configuredISOStores(ISOStoresFile)
	if err != nil {
		return ISOShareResult{}, err
	}
	return verifySharedISO(ctx, stores, request)
}

func verifySharedISO(ctx context.Context, stores []ISOStore, request ISOShareRequest) (ISOShareResult, error) {
	if !request.Valid() {
		return ISOShareResult{}, ErrISOSelection
	}
	var store ISOStore
	var path, revision string
	matching := request.Source == (ExternalISO{})
	if !matching {
		store, _ = findISOStore(stores, request.Source.Store)
		path, revision = request.Source.Path, request.Source.Revision
	} else {
		for _, candidate := range stores {
			if candidate.SharedID == request.Match.SharedID {
				store = candidate
				break
			}
		}
		path = request.Match.Path
	}
	if store.SharedID == "" {
		return ISOShareResult{}, ErrISOShare
	}
	file, entry, err := openISOFromStore(store, path, revision)
	if err != nil {
		return ISOShareResult{}, err
	}
	defer file.Close()
	if matching && request.Match.Bytes != entry.Bytes {
		return ISOShareResult{}, ErrISOContent
	}
	sum, err := fingerprintISO(ctx, file, store, entry)
	if err != nil {
		return ISOShareResult{}, err
	}
	fingerprint := ISOFingerprint{SharedID: store.SharedID, Path: path, Bytes: entry.Bytes, SHA256: sum}
	if matching && request.Match != fingerprint {
		return ISOShareResult{}, ErrISOContent
	}
	return ISOShareResult{File: entry.ISO, Fingerprint: fingerprint}, nil
}

func FingerprintExternalISO(ctx context.Context, ref ExternalISO) (string, int64, error) {
	if !ref.Valid() {
		return "", 0, ErrISOSelection
	}
	stores, err := configuredISOStores(ISOStoresFile)
	if err != nil {
		return "", 0, err
	}
	store, err := findISOStore(stores, ref.Store)
	if err != nil {
		return "", 0, err
	}
	file, entry, err := openISOFromStore(store, ref.Path, ref.Revision)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	sum, err := fingerprintISO(ctx, file, store, entry)
	return sum, entry.Bytes, err
}

func fingerprintISO(ctx context.Context, file *os.File, store ISOStore, entry ISOEntry) (string, error) {
	hash := sha256.New()
	buffer := make([]byte, 256*1024)
	for offset := int64(0); offset < entry.Bytes; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		chunk := buffer[:min(int64(len(buffer)), entry.Bytes-offset)]
		n, err := file.ReadAt(chunk, offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return "", ErrISOFile
		}
		if n != len(chunk) {
			return "", ErrISORevision
		}
		_, _ = hash.Write(chunk)
		offset += int64(n)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var info unix.Stat_t
	if unix.Fstat(int(file.Fd()), &info) != nil || externalISOEntry(store, entry.Path, info).ISO != entry.ISO {
		return "", ErrISORevision
	}
	// Verify the published path still identifies the file that was hashed.
	if _, err := resolveISOEntry(store, entry.Path, entry.ISO.Revision); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

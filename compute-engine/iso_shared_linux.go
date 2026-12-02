package compute

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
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

	hash := sha256.New()
	buffer := make([]byte, 256*1024)
	for offset := int64(0); offset < entry.Bytes; {
		if err := ctx.Err(); err != nil {
			return ISOShareResult{}, err
		}
		chunk := buffer[:min(int64(len(buffer)), entry.Bytes-offset)]
		n, err := file.ReadAt(chunk, offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return ISOShareResult{}, ErrISOFile
		}
		if n != len(chunk) {
			return ISOShareResult{}, ErrISORevision
		}
		_, _ = hash.Write(chunk)
		offset += int64(n)
	}
	if err := ctx.Err(); err != nil {
		return ISOShareResult{}, err
	}
	var info unix.Stat_t
	if unix.Fstat(int(file.Fd()), &info) != nil || externalISOEntry(store, path, info).ISO != entry.ISO {
		return ISOShareResult{}, ErrISORevision
	}
	// Verify the published path still identifies the file that was hashed.
	if _, err := resolveISOEntry(store, path, entry.ISO.Revision); err != nil {
		return ISOShareResult{}, err
	}
	fingerprint := ISOFingerprint{SharedID: store.SharedID, Path: path, Bytes: entry.Bytes, SHA256: hex.EncodeToString(hash.Sum(nil))}
	if matching && request.Match != fingerprint {
		return ISOShareResult{}, ErrISOContent
	}
	return ISOShareResult{File: entry.ISO, Fingerprint: fingerprint}, nil
}

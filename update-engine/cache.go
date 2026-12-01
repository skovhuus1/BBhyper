package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
)

const (
	maxManifestSize  = 128 * 1024
	maxSignatureSize = 1024
)

type StagedUpdate struct {
	ID       string   `json:"id"`
	Manifest Manifest `json:"manifest"`
	Reused   bool     `json:"reused"`
}

type signedUpdate struct {
	manifest  Manifest
	payload   []byte
	signature []byte
}

func (u signedUpdate) id() string {
	hash := sha256.Sum256(u.payload)
	return hex.EncodeToString(hash[:])
}

func (u signedUpdate) packageAsset() Asset {
	return u.manifest.Artifacts[slices.Index(assets, Package)]
}

func DecodeSignature(data []byte) ([]byte, error) {
	signature, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(signature) != ed25519.SignatureSize {
		return nil, errors.New("invalid release signature format")
	}
	return signature, nil
}

// Stage imports a stable snapshot of a signed offline package into a private
// cache. The caller supplies the installed-version policy and trust anchors.
func Stage(ctx context.Context, source *os.Root, directory string, policy Policy, keys []ed25519.PublicKey) (StagedUpdate, error) {
	if err := ctx.Err(); err != nil {
		return StagedUpdate{}, err
	}
	update, err := readSignedUpdate(source, keys)
	if err != nil {
		return StagedUpdate{}, err
	}
	if err := policy.check(update.manifest); err != nil {
		return StagedUpdate{}, err
	}
	return stageVerified(ctx, directory, update, keys, func() (io.ReadCloser, error) {
		pkg, info, err := openRegular(source, Package)
		if err != nil {
			return nil, err
		}
		if info.Size() != update.packageAsset().Size {
			pkg.Close()
			return nil, errors.New("update package size differs from the signed manifest")
		}
		return pkg, nil
	})
}

func stageVerified(ctx context.Context, directory string, update signedUpdate, keys []ed25519.PublicKey, openPackage func() (io.ReadCloser, error)) (StagedUpdate, error) {
	if err := ctx.Err(); err != nil {
		return StagedUpdate{}, err
	}
	result := StagedUpdate{ID: update.id(), Manifest: update.manifest}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return StagedUpdate{}, err
	}
	cache, err := os.OpenRoot(directory)
	if err != nil {
		return StagedUpdate{}, err
	}
	defer cache.Close()

	if _, err := cache.Lstat(result.ID); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return StagedUpdate{}, err
		}
		return reuseStaged(cache, result, keys)
	}

	temp := ".incoming-" + rand.Text()
	if err := cache.Mkdir(temp, 0700); err != nil {
		return StagedUpdate{}, err
	}
	defer cache.RemoveAll(temp)
	if err := stageFiles(ctx, cache, temp, update, openPackage); err != nil {
		return StagedUpdate{}, err
	}
	if err := ctx.Err(); err != nil {
		return StagedUpdate{}, err
	}
	if err := cache.Rename(temp, result.ID); err != nil {
		if _, statErr := cache.Lstat(result.ID); statErr == nil {
			return reuseStaged(cache, result, keys)
		}
		return StagedUpdate{}, fmt.Errorf("publish verified update: %w", err)
	}
	if err := syncDirectory(cache); err != nil {
		return StagedUpdate{}, err
	}
	return result, nil
}

func stageFiles(ctx context.Context, cache *os.Root, temp string, update signedUpdate, openPackage func() (io.ReadCloser, error)) error {
	staging, err := cache.OpenRoot(temp)
	if err != nil {
		return err
	}
	defer staging.Close()

	packageFile, err := openPackage()
	if err != nil {
		return err
	}
	defer packageFile.Close()
	reader := contextReader{ctx: ctx, reader: packageFile}
	limited := &io.LimitedReader{R: reader, N: update.packageAsset().Size}
	if err := writeSyncedFile(staging, Package, limited); err != nil {
		return err
	}
	var extra [1]byte
	if _, err := io.ReadFull(reader, extra[:]); err != io.EOF {
		if err != nil {
			return err
		}
		return errors.New("update package exceeds the signed size")
	}
	if err := update.manifest.VerifyArtifact(staging, Package); err != nil {
		return err
	}
	if err := writeSyncedFile(staging, ManifestFile, bytes.NewReader(update.payload)); err != nil {
		return err
	}
	if err := writeSyncedFile(staging, SignatureFile, bytes.NewReader(update.signature)); err != nil {
		return err
	}
	return syncDirectory(staging)
}

func reuseStaged(cache *os.Root, result StagedUpdate, keys []ed25519.PublicKey) (StagedUpdate, error) {
	info, err := cache.Lstat(result.ID)
	if err != nil {
		return StagedUpdate{}, err
	}
	if !info.IsDir() {
		return StagedUpdate{}, errors.New("update cache entry is not a directory")
	}
	cached, err := cache.OpenRoot(result.ID)
	if err != nil {
		return StagedUpdate{}, err
	}
	defer cached.Close()
	update, err := readSignedUpdate(cached, keys)
	if err != nil {
		return StagedUpdate{}, fmt.Errorf("verify cached release: %w", err)
	}
	if update.id() != result.ID {
		return StagedUpdate{}, errors.New("cached manifest does not match the requested release")
	}
	if err := update.manifest.VerifyArtifact(cached, Package); err != nil {
		return StagedUpdate{}, fmt.Errorf("verify cached update package: %w", err)
	}
	if err := syncDirectory(cache); err != nil {
		return StagedUpdate{}, err
	}
	result.Reused = true
	return result, nil
}

func readSignedUpdate(root *os.Root, keys []ed25519.PublicKey) (signedUpdate, error) {
	if len(keys) == 0 {
		return signedUpdate{}, errors.New("a trusted release signing key is required")
	}
	payload, err := readMetadata(root, ManifestFile, maxManifestSize)
	if err != nil {
		return signedUpdate{}, err
	}
	signatureFile, err := readMetadata(root, SignatureFile, maxSignatureSize)
	if err != nil {
		return signedUpdate{}, err
	}
	return verifySignedUpdate(payload, signatureFile, keys)
}

func verifySignedUpdate(payload, signatureFile []byte, keys []ed25519.PublicKey) (signedUpdate, error) {
	signature, err := DecodeSignature(signatureFile)
	if err != nil {
		return signedUpdate{}, err
	}
	for _, key := range keys {
		if len(key) == ed25519.PublicKeySize && ed25519.Verify(key, payload, signature) {
			manifest, err := Parse(payload)
			return signedUpdate{manifest: manifest, payload: payload, signature: signatureFile}, err
		}
	}
	return signedUpdate{}, errors.New("release manifest is not signed by a trusted key")
}

func readMetadata(root *os.Root, name string, limit int64) ([]byte, error) {
	file, info, err := openRegular(root, name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info.Size() > limit {
		return nil, fmt.Errorf("%s exceeds the release metadata size limit", name)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != info.Size() {
		return nil, fmt.Errorf("%s changed during import", name)
	}
	return data, nil
}

func writeSyncedFile(root *os.Root, name string, source io.Reader) error {
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, source); err != nil {
		return errors.Join(err, file.Close())
	}
	return errors.Join(file.Sync(), file.Close())
}

func syncDirectory(root *os.Root) error {
	// Linux appliance caches need a durable directory entry after an atomic rename.
	if runtime.GOOS != "linux" {
		return nil
	}
	directory, err := root.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

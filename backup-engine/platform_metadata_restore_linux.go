//go:build linux

package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"filippo.io/age"
	"golang.org/x/sys/unix"
)

type platformMetadataPermissions struct {
	Path string `json:"path"`
	UID  int    `json:"uid"`
	GID  int    `json:"gid"`
	Mode int64  `json:"mode"`
}

// VerifyPlatformMetadata authenticates the ciphertext against the digest
// provided by the original backup receipt and reads the entire age stream.
func VerifyPlatformMetadata(ctx context.Context, input, digest string, identities ...age.Identity) (PlatformMetadataReceipt, error) {
	return readPlatformMetadata(ctx, input, digest, nil, nil, identities...)
}

// StagePlatformMetadata publishes a private directory only after the backup
// has been authenticated and every entry has been checked and written.
func StagePlatformMetadata(ctx context.Context, input, digest, output string, identities ...age.Identity) (PlatformMetadataReceipt, error) {
	if !filepath.IsAbs(output) {
		return PlatformMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	staged, err := os.MkdirTemp(filepath.Dir(output), ".bbh-metadata-stage-*")
	if err != nil {
		return PlatformMetadataReceipt{}, err
	}
	defer os.RemoveAll(staged)
	directory, err := os.OpenRoot(staged)
	if err != nil {
		return PlatformMetadataReceipt{}, err
	}
	defer directory.Close()

	receipt, err := readPlatformMetadata(ctx, input, digest, directory, nil, identities...)
	if err != nil {
		return PlatformMetadataReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return PlatformMetadataReceipt{}, err
	}
	if err := syncPlatformMetadataTree(staged); err != nil {
		return PlatformMetadataReceipt{}, err
	}
	if err := publishPlatformMetadata(staged, output); err != nil {
		return PlatformMetadataReceipt{}, err
	}
	return receipt, nil
}

type ArchivedVMDefinition struct {
	Config            []byte
	LocalDiskIdentity string
}

// ReadPlatformVMDefinition extracts a single VM definition after checking the
// entire ciphertext. It does not stage the management database or credentials.
func ReadPlatformVMDefinition(ctx context.Context, input, digest, vmID string, identities ...age.Identity) (PlatformMetadataReceipt, ArchivedVMDefinition, error) {
	if !ValidID(vmID) {
		return PlatformMetadataReceipt{}, ArchivedVMDefinition{}, ErrPlatformMetadataIntegrity
	}
	selection := platformVMDefinitionSelection{id: vmID}
	receipt, err := readPlatformMetadata(ctx, input, digest, nil, &platformMetadataSelection{vm: &selection}, identities...)
	if err != nil {
		return PlatformMetadataReceipt{}, ArchivedVMDefinition{}, err
	}
	if selection.retired || len(selection.definition.Config) == 0 {
		return PlatformMetadataReceipt{}, ArchivedVMDefinition{}, ErrPlatformVMDefinitionUnavailable
	}
	return receipt, selection.definition, nil
}

const platformArchivedQuorumConfig = "etc/bbhyper/quorum-admin/quorum.json"

type platformMetadataSelection struct {
	vm           *platformVMDefinitionSelection
	quorum       io.Writer
	quorumConfig []byte
}

// CopyPlatformQuorumEvidence authenticates the complete archive and extracts
// only its quorum snapshot and public configuration. Callers must discard the
// output unless the operation succeeds.
func CopyPlatformQuorumEvidence(ctx context.Context, input, digest string, output io.Writer, identities ...age.Identity) (PlatformMetadataReceipt, []byte, error) {
	if output == nil {
		return PlatformMetadataReceipt{}, nil, ErrPlatformMetadataIntegrity
	}
	selection := platformMetadataSelection{quorum: output}
	receipt, err := readPlatformMetadata(ctx, input, digest, nil, &selection, identities...)
	if err != nil {
		return PlatformMetadataReceipt{}, nil, err
	}
	if !receipt.Quorum || len(selection.quorumConfig) == 0 {
		return PlatformMetadataReceipt{}, nil, errors.New("the archive has no quorum snapshot and source identity")
	}
	return receipt, selection.quorumConfig, nil
}

func (selection *platformMetadataSelection) read(archive *tar.Reader, name string, entry *tar.Header) (bool, error) {
	if selection == nil {
		return false, nil
	}
	if selection.quorum != nil && name == platformArchivedQuorumConfig {
		if entry.Size <= 0 || entry.Size > 8<<10 {
			return true, ErrPlatformMetadataIntegrity
		}
		raw, err := io.ReadAll(archive)
		if err != nil || int64(len(raw)) != entry.Size {
			return true, errors.Join(ErrPlatformMetadataIntegrity, err)
		}
		selection.quorumConfig = raw
		return true, nil
	}
	return selection.vm.read(archive, name, entry)
}

var ErrPlatformVMDefinitionUnavailable = errors.New("the archive has no active definition for the requested VM")

type platformVMDefinitionSelection struct {
	id         string
	definition ArchivedVMDefinition
	retired    bool
}

func (selection *platformVMDefinitionSelection) read(archive *tar.Reader, name string, entry *tar.Header) (bool, error) {
	if selection == nil {
		return false, nil
	}
	switch name {
	case "etc/bbhyper/vms/.deleted/" + selection.id + ".json":
		selection.retired = true
	case "etc/bbhyper/vms/" + selection.id + ".json":
		if entry.Size == 0 || entry.Size > 32*1024 {
			return true, ErrPlatformMetadataIntegrity
		}
		var err error
		selection.definition.Config, err = io.ReadAll(archive)
		if err != nil || int64(len(selection.definition.Config)) != entry.Size {
			return true, errors.Join(ErrPlatformMetadataIntegrity, err)
		}
		if digest := entry.PAXRecords[platformLocalDiskPAX]; digest != "" {
			decoded, err := hex.DecodeString(digest)
			if err != nil || len(decoded) != sha256.Size || hex.EncodeToString(decoded) != digest {
				return true, ErrPlatformMetadataIntegrity
			}
			selection.definition.LocalDiskIdentity = digest
		}
		return true, nil
	}
	return false, nil
}

func syncPlatformMetadataTree(staged string) error {
	return filepath.WalkDir(staged, func(name string, entry os.DirEntry, err error) error {
		if err != nil || !entry.IsDir() {
			return err
		}
		dir, err := os.Open(name)
		if err != nil {
			return err
		}
		defer dir.Close()
		return dir.Sync()
	})
}

func readPlatformMetadata(ctx context.Context, input, digest string, directory *os.Root, selection *platformMetadataSelection, identities ...age.Identity) (PlatformMetadataReceipt, error) {
	expected, err := hex.DecodeString(digest)
	if err != nil || len(expected) != sha256.Size || len(identities) == 0 {
		return PlatformMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}
	file, err := os.OpenFile(input, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return PlatformMetadataReceipt{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return PlatformMetadataReceipt{}, err
	}
	if !info.Mode().IsRegular() {
		return PlatformMetadataReceipt{}, ErrPlatformMetadataIntegrity
	}

	hash := sha256.New()
	decrypted, err := age.Decrypt(io.TeeReader(contextReader{ctx, file}, hash), identities...)
	if err != nil {
		return PlatformMetadataReceipt{}, errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	archive := tar.NewReader(decrypted)
	rawHeader, err := readOffsiteMetadata(archive, platformMetadataHeader, 1024)
	var header PlatformMetadataHeader
	if err != nil || json.Unmarshal(rawHeader, &header) != nil || !header.valid() {
		return PlatformMetadataReceipt{}, errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	contents, err := readPlatformEntries(ctx, archive, header, directory, selection)
	if err != nil {
		return PlatformMetadataReceipt{}, err
	}
	var trailing [1]byte
	if count, err := io.ReadFull(decrypted, trailing[:]); count != 0 || !errors.Is(err, io.EOF) ||
		!bytes.Equal(expected, hash.Sum(nil)) {
		return PlatformMetadataReceipt{}, errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	return PlatformMetadataReceipt{PlatformMetadataHeader: header, SHA256: hex.EncodeToString(expected),
		Files: contents.Files, DatabaseBytes: contents.DatabaseBytes, QuorumBytes: contents.QuorumBytes}, nil
}

func readPlatformEntries(ctx context.Context, archive *tar.Reader, header PlatformMetadataHeader, directory *os.Root, selection *platformMetadataSelection) (platformMetadataContents, error) {
	var contents platformMetadataContents
	var permissions []platformMetadataPermissions
	seen := make(map[string]bool)
	database := io.Discard
	var databaseFile, quorumFile *os.File
	quorumDigest := newPlatformQuorumDigest()
	var quorum io.Writer = quorumDigest
	if selection != nil && selection.quorum != nil {
		quorum = io.MultiWriter(selection.quorum, quorumDigest)
	}
	chunk, quorumChunk := 0, 0
	for {
		if err := ctx.Err(); err != nil {
			return platformMetadataContents{}, err
		}
		entry, err := archive.Next()
		if err != nil {
			return platformMetadataContents{}, errors.Join(ErrPlatformMetadataIntegrity, err)
		}
		if entry.Typeflag != tar.TypeReg || entry.Size < 0 {
			return platformMetadataContents{}, ErrPlatformMetadataIntegrity
		}
		if entry.Name == platformMetadataEnd {
			break
		}
		if entry.Name == platformDatabasePrefix+strconv.Itoa(chunk) && header.Database && quorumChunk == 0 {
			if entry.Size == 0 || entry.Size > platformDatabaseChunk {
				return platformMetadataContents{}, ErrPlatformMetadataIntegrity
			}
			if chunk == 0 {
				if err := checkPlatformDumpSignature(archive, entry.Size); err != nil {
					return platformMetadataContents{}, err
				}
				if directory != nil {
					databaseFile, err = directory.OpenFile(platformDatabaseFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
					if err != nil {
						return platformMetadataContents{}, err
					}
					defer databaseFile.Close()
					database = databaseFile
				}
				if _, err := io.WriteString(database, "PGDMP"); err != nil {
					return platformMetadataContents{}, err
				}
				entry.Size -= 5
				contents.DatabaseBytes += 5
			}
			count, err := Copy(ctx, database, archive)
			if err != nil || count != entry.Size {
				return platformMetadataContents{}, errors.Join(ErrPlatformMetadataIntegrity, err)
			}
			contents.DatabaseBytes += count
			chunk++
			continue
		}
		if entry.Name == platformQuorumPrefix+strconv.Itoa(quorumChunk) && header.Quorum && header.Database == (chunk > 0) {
			if entry.Size == 0 || entry.Size > platformDatabaseChunk {
				return platformMetadataContents{}, ErrPlatformMetadataIntegrity
			}
			if quorumChunk == 0 && directory != nil {
				quorumFile, err = directory.OpenFile(platformQuorumFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
				if err != nil {
					return platformMetadataContents{}, err
				}
				defer quorumFile.Close()
				quorum = io.MultiWriter(quorumFile, quorumDigest)
			}
			count, err := Copy(ctx, quorum, archive)
			if err != nil || count != entry.Size {
				return platformMetadataContents{}, errors.Join(ErrPlatformMetadataIntegrity, err)
			}
			contents.QuorumBytes += count
			quorumChunk++
			continue
		}
		name, ok := platformMetadataFileName(entry.Name)
		if !ok || seen[name] || chunk != 0 || quorumChunk != 0 || entry.Mode < 0 || entry.Mode > 07777 || entry.Uid < 0 || entry.Gid < 0 {
			return platformMetadataContents{}, ErrPlatformMetadataIntegrity
		}
		seen[name] = true
		selected, err := selection.read(archive, name, entry)
		if err != nil {
			return platformMetadataContents{}, err
		}
		if !selected {
			if err := readPlatformConfigFile(ctx, archive, directory, name, entry.Size, header); err != nil {
				return platformMetadataContents{}, err
			}
		}
		if directory != nil {
			permissions = append(permissions, platformMetadataPermissions{Path: name, UID: entry.Uid, GID: entry.Gid, Mode: entry.Mode})
		}
		contents.Files++
	}
	if !seen["etc/bbhyper-agent/agent-id"] || !seen["etc/bbhyper/version"] || header.Database != (chunk > 0) ||
		header.Quorum != (quorumChunk > 0) || header.Quorum && !quorumDigest.valid() {
		return platformMetadataContents{}, ErrPlatformMetadataIntegrity
	}
	if err := validatePlatformMetadataEnd(archive, contents); err != nil {
		return platformMetadataContents{}, err
	}
	for _, file := range []*os.File{databaseFile, quorumFile} {
		if file != nil {
			if err := errors.Join(file.Sync(), file.Close()); err != nil {
				return platformMetadataContents{}, err
			}
		}
	}
	if directory != nil {
		encoded, err := json.Marshal(permissions)
		if err != nil {
			return platformMetadataContents{}, err
		}
		if err := writeStagedPlatformFile(ctx, directory, "node-permissions.json", bytes.NewReader(encoded), int64(len(encoded))); err != nil {
			return platformMetadataContents{}, err
		}
	}
	return contents, nil
}

func platformMetadataFileName(entry string) (string, bool) {
	name, found := strings.CutPrefix(entry, platformFilePrefix)
	return name, found && allowedPlatformPath(name)
}

func validatePlatformMetadataEnd(archive *tar.Reader, observed platformMetadataContents) error {
	summary, err := io.ReadAll(io.LimitReader(archive, 1025))
	if err != nil || len(summary) > 1024 {
		return errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	var expected platformMetadataContents
	if json.Unmarshal(summary, &expected) != nil || expected != observed {
		return ErrPlatformMetadataIntegrity
	}
	if _, err := archive.Next(); !errors.Is(err, io.EOF) {
		return errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	return nil
}

func checkPlatformDumpSignature(archive *tar.Reader, size int64) error {
	var marker [5]byte
	if size < int64(len(marker)) {
		return ErrPlatformMetadataIntegrity
	}
	if _, err := io.ReadFull(archive, marker[:]); err != nil || string(marker[:]) != "PGDMP" {
		return errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	return nil
}

func readPlatformConfigFile(ctx context.Context, archive *tar.Reader, directory *os.Root, name string,
	size int64, header PlatformMetadataHeader) error {
	var expected string
	switch name {
	case "etc/bbhyper-agent/agent-id":
		expected = header.Node
	case "etc/bbhyper/version":
		expected = header.PlatformVersion
	}
	var input io.Reader = archive
	if expected != "" {
		if size > 1024 {
			return ErrPlatformMetadataIntegrity
		}
		value, err := io.ReadAll(archive)
		if err != nil || string(bytes.TrimSpace(value)) != expected {
			return errors.Join(ErrPlatformMetadataIntegrity, err)
		}
		input = bytes.NewReader(value)
	}
	if directory == nil {
		count, err := Copy(ctx, io.Discard, input)
		if count != size || err != nil {
			return errors.Join(ErrPlatformMetadataIntegrity, err)
		}
		return nil
	}
	return writeStagedPlatformFile(ctx, directory, filepath.Join("node", name), input, size)
}

func writeStagedPlatformFile(ctx context.Context, directory *os.Root, name string, input io.Reader, size int64) error {
	if err := directory.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	target, err := directory.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer target.Close()
	if written, err := Copy(ctx, target, input); err != nil || written != size {
		return errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	if err := target.Sync(); err != nil {
		return err
	}
	return target.Close()
}

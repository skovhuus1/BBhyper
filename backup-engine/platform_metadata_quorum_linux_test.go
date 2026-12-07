//go:build linux

package backup

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"filippo.io/age"
)

func TestPlatformQuorumChecksum(t *testing.T) {
	data := bytes.Repeat([]byte{9}, 4096)
	hash := sha256.Sum256(data)
	snapshot := append(data, hash[:]...)
	badTrailer := bytes.Clone(snapshot)
	badTrailer[len(badTrailer)-1] ^= 1
	badPayload := bytes.Clone(snapshot)
	badPayload[len(data)-1] ^= 1
	for _, width := range []int{15, 32, 513, 8192} {
		for _, candidate := range []struct {
			data  []byte
			valid bool
		}{
			{data: snapshot, valid: true},
			{data: badTrailer},
			{data: badPayload},
			{data: snapshot[:len(snapshot)-32]},
		} {
			digest := newPlatformQuorumDigest()
			for offset := 0; offset < len(candidate.data); offset += width {
				p := candidate.data[offset:min(offset+width, len(candidate.data))]
				if written, err := digest.Write(p); err != nil || written != len(p) {
					t.Fatalf("hash snapshot bytes: %d, %v", written, err)
				}
			}
			if digest.valid() != candidate.valid {
				t.Fatalf("unexpected snapshot integrity result for %d bytes in %d-byte chunks", len(candidate.data), width)
			}
		}
	}
}

func TestPlatformQuorumBackupFixture(t *testing.T) {
	root, staged := os.Getenv("BBHYPER_TEST_QUORUM_SOURCE"), os.Getenv("BBHYPER_TEST_QUORUM_STAGE")
	if root == "" || staged == "" {
		t.Skip("requires the isolated native quorum fixture")
	}
	header, err := platformMetadataHeaderForRoot(root)
	if err != nil || !header.Quorum || header.Format != platformQuorumVersion {
		t.Fatalf("the backup did not detect the configured quorum: %+v, %v", header, err)
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "capture.age")
	dump := []byte("PGDMP test record from management archive")
	receipt, err := capturePlatformMetadata(t.Context(), root, archive, header, identity.Recipient(),
		func(output io.Writer) error {
			_, err := output.Write(dump)
			return err
		})
	if err != nil || !validPlatformQuorumSize(receipt.QuorumBytes) || receipt.DatabaseBytes != int64(len(dump)) {
		t.Fatalf("capture the complete quorum archive: %+v, %v", receipt, err)
	}
	wrongDigest := "0" + receipt.SHA256[1:]
	if wrongDigest == receipt.SHA256 {
		wrongDigest = "1" + receipt.SHA256[1:]
	}
	if _, err := StagePlatformMetadata(t.Context(), archive, wrongDigest, staged, identity); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("staging accepted an incorrect archive checksum: %v", err)
	}
	result, err := StagePlatformMetadata(t.Context(), archive, receipt.SHA256, staged, identity)
	if err != nil || result != receipt {
		t.Fatalf("stage the quorum archive: %+v, %v", result, err)
	}
	if stagedDump, err := os.ReadFile(filepath.Join(staged, platformDatabaseFile)); err != nil || !bytes.Equal(stagedDump, dump) {
		t.Fatalf("the database and quorum streams were not kept separate: %v", err)
	}
	var evidence bytes.Buffer
	got, config, err := CopyPlatformQuorumEvidence(t.Context(), archive, receipt.SHA256, &evidence, identity)
	originalConfig, configErr := os.ReadFile(filepath.Join(root, platformArchivedQuorumConfig))
	if err != nil || configErr != nil || got != receipt || !bytes.Equal(config, originalConfig) {
		t.Fatalf("read only the verified quorum evidence and identity: %v, %v", err, configErr)
	}
	snapshot, err := os.ReadFile(filepath.Join(staged, platformQuorumFile))
	if err != nil || !bytes.Equal(evidence.Bytes(), snapshot) {
		t.Fatalf("selective evidence differs from the verified staged snapshot: %v", err)
	}
	if err := os.WriteFile(filepath.Join(staged, "archive.sha256"), []byte(receipt.SHA256), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := CopyPlatformQuorumEvidence(t.Context(), archive, wrongDigest, io.Discard, identity); !errors.Is(err, ErrPlatformMetadataIntegrity) {
		t.Fatalf("quorum extraction accepted an incorrect archive checksum: %v", err)
	}

	info, err := os.Stat(filepath.Join(staged, platformQuorumFile))
	if err != nil || info.Size() != receipt.QuorumBytes || info.Mode().Perm() != 0600 {
		t.Fatalf("quorum snapshot did not stage as a private exact file: %+v, %v", info, err)
	}
}

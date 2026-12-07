//go:build linux

package backup

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
)

const (
	platformMetadataBundleSuffix = ".bbh-metadata"
	platformMetadataBundleMagic  = "BBHYPER-METADATA-BUNDLE-V1"
	platformMetadataBundleFooter = 4 + len(platformMetadataBundleMagic)
	platformMetadataReceiptLimit = 4096
)

// The receipt follows the ciphertext so both can be published atomically in one file.
func writePlatformMetadataBundleReceipt(output io.Writer, receipt RepositoryMetadataReceipt) error {
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	if len(raw) > platformMetadataReceiptLimit {
		return ErrPlatformMetadataIntegrity
	}
	var footer [platformMetadataBundleFooter]byte
	binary.BigEndian.PutUint32(footer[:4], uint32(len(raw)))
	copy(footer[4:], platformMetadataBundleMagic)

	if _, err := output.Write(raw); err != nil {
		return err
	}
	_, err = output.Write(footer[:])
	return err
}

func readPlatformMetadataBundleReceipt(input io.ReaderAt, bytes int64, repository, generation string) (RepositoryMetadataReceipt, int64, error) {
	var receipt RepositoryMetadataReceipt
	footerOffset := bytes - int64(platformMetadataBundleFooter)
	if footerOffset < 2 {
		return receipt, 0, ErrPlatformMetadataIntegrity
	}
	var footer [platformMetadataBundleFooter]byte
	if _, err := input.ReadAt(footer[:], footerOffset); err != nil {
		return receipt, 0, errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	size := int64(binary.BigEndian.Uint32(footer[:4]))
	if string(footer[4:]) != platformMetadataBundleMagic || size <= 0 ||
		size > platformMetadataReceiptLimit || size >= footerOffset {
		return receipt, 0, ErrPlatformMetadataIntegrity
	}

	ciphertextBytes := footerOffset - size
	raw := make([]byte, size)
	if _, err := input.ReadAt(raw, ciphertextBytes); err != nil {
		return receipt, 0, errors.Join(ErrPlatformMetadataIntegrity, err)
	}
	if json.Unmarshal(raw, &receipt) != nil || !receipt.validFor(repository, generation) {
		return RepositoryMetadataReceipt{}, 0, ErrPlatformMetadataIntegrity
	}
	return receipt, ciphertextBytes, nil
}

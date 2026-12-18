package compute

import "strings"

const (
	DiskUploadChunk       = 4 << 20
	DiskUploadLimit int64 = 2 << 40
)

// Only standalone disk images and single-file VM bundles can be uploaded.
func DiskUploadName(key, format string) string {
	if !ValidMediaDigest(key) {
		return ""
	}
	switch format {
	case "qcow2", "vmdk", "vhd", "vhdx", "raw", "ova", "xva", "xva.gz", "xva.zst":
	default:
		return ""
	}
	name := "upload-" + key + "." + format
	if DiskImportSourceFormat(name) == "" || strings.ContainsAny(name, "/\\") {
		return ""
	}
	return name
}

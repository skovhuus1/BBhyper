package compute

type VMExport struct {
	VMID         string `json:"vmId"`
	Path         string `json:"path"`
	SHA256       string `json:"sha256"`
	Bytes        int64  `json:"bytes"`
	VirtualBytes uint64 `json:"virtualBytes"`
}

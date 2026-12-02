package compute

type DiskConversion struct {
	SourceFormat string `json:"sourceFormat"`
	Format       string `json:"format"`
	VirtualBytes uint64 `json:"virtualBytes"`
}

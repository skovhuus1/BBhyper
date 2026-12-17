package compute

const MaxFilesystemSnapshotGenerations = 65536

type FilesystemSnapshotCatalogQuery struct {
	VMID   string `json:"vmId"`
	PlanID string `json:"planId"`
}

func (query FilesystemSnapshotCatalogQuery) Valid() bool {
	return ValidID(query.VMID) && ValidID(query.PlanID)
}

type FilesystemSnapshotCatalog struct {
	FilesystemSnapshotCatalogQuery
	SourceRevision string   `json:"sourceRevision"`
	SourceState    string   `json:"sourceState"`
	ReplaceCapable bool     `json:"replaceCapable,omitempty"`
	RestoreCapable bool     `json:"restoreCapable"`
	Generations    []string `json:"generations"`
}

func (catalog FilesystemSnapshotCatalog) Valid(query FilesystemSnapshotCatalogQuery) bool {
	if !query.Valid() || catalog.FilesystemSnapshotCatalogQuery != query || !ValidMediaDigest(catalog.SourceRevision) ||
		catalog.Generations == nil || len(catalog.Generations) > MaxFilesystemSnapshotGenerations {
		return false
	}
	switch catalog.SourceState {
	case "running", "paused", "stopped":
	default:
		return false
	}
	seen := make(map[string]bool, len(catalog.Generations))
	for _, generation := range catalog.Generations {
		if !ValidID(generation) || seen[generation] {
			return false
		}
		seen[generation] = true
	}
	return true
}

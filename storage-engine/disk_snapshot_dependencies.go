package storage

// DiskSnapshotDependencies describes observed dependencies of the managed disk.
// The inventory omits it when the disk or its metadata could not be inspected.
type DiskSnapshotDependencies struct {
	Snapshots  uint32 `json:"snapshots"`
	WithClones uint32 `json:"withClones,omitempty"`
	WithHolds  uint32 `json:"withHolds,omitempty"`
	Bookmarks  uint32 `json:"bookmarks,omitempty"`
}

func (d DiskSnapshotDependencies) Valid(native bool) bool {
	if !native {
		return d.WithClones == 0 && d.WithHolds == 0 && d.Bookmarks == 0
	}
	return d.WithClones <= d.Snapshots && d.WithHolds <= d.Snapshots
}

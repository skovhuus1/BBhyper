package backup

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
)

var ErrDataDiskMissing = errors.New("the data disk is absent from the recovery point")

type PointDataDisk struct {
	ID      string `json:"id"`
	Slot    uint8  `json:"slot"`
	SizeGiB uint64 `json:"sizeGiB"`
}

func (m Manifest) VerifiedDiskLayout() VerifiedBackupDisks {
	disks, err := m.DataDiskSummaries()
	return VerifiedBackupDisks{SystemBytes: m.VirtualBytes, DataDisks: disks, DataDiskMetadataInvalid: err != nil}
}

func validPointDataDisks(vmID string, disks []PointDataDisk) bool {
	seen := make(map[string]bool, len(disks))
	var previous uint8
	for _, disk := range disks {
		if !ValidID(disk.ID) || disk.ID == vmID || seen[disk.ID] || disk.Slot <= previous ||
			disk.Slot > MaxDataDisks || disk.SizeGiB == 0 || disk.SizeGiB > math.MaxInt64>>30 {
			return false
		}
		previous = disk.Slot
		seen[disk.ID] = true
	}
	return true
}

func (m Manifest) DataDiskSummaries() ([]PointDataDisk, error) {
	files := make(map[string]bool)
	for _, file := range m.Files {
		id, found := dataDiskID(file.Name, ".qcow2")
		if !found {
			id, found = dataDiskID(file.Name, ".index")
		}
		if found {
			if files[id] {
				return nil, ErrIntegrity
			}
			files[id] = true
		}
	}
	if len(files) == 0 {
		if len(m.ChunkedDataDisks) != 0 {
			return nil, ErrIntegrity
		}
		return nil, nil
	}
	var definition struct {
		DataDisks []PointDataDisk `json:"dataDisks"`
	}
	if err := json.Unmarshal(m.Definition, &definition); err != nil || len(definition.DataDisks) > MaxDataDisks {
		return nil, ErrIntegrity
	}
	disks := slices.DeleteFunc(definition.DataDisks, func(disk PointDataDisk) bool { return disk == (PointDataDisk{}) })
	if len(disks) != len(files) || !validPointDataDisks(m.VMID, disks) {
		return nil, ErrIntegrity
	}
	for _, disk := range disks {
		if !files[disk.ID] {
			return nil, ErrIntegrity
		}
		if indexed, found := m.ChunkedDataDisks[disk.ID]; found {
			if indexed.VirtualBytes != disk.SizeGiB<<30 || !slices.ContainsFunc(m.Files,
				func(file File) bool { return file.Name == dataDiskIndexName(disk.ID) }) {
				return nil, ErrIntegrity
			}
		}
	}
	for id := range m.ChunkedDataDisks {
		if !files[id] {
			return nil, ErrIntegrity
		}
	}
	return disks, nil
}

// DiskFile returns the sealed artifact and its recorded virtual capacity.
// An empty disk ID selects the system disk, including older backups.
func (m Manifest) DiskFile(diskID string) (File, uint64, error) {
	name, capacity := m.diskFileName(), m.VirtualBytes
	if diskID != "" {
		disks, err := m.DataDiskSummaries()
		if err != nil {
			return File{}, 0, err
		}
		index := slices.IndexFunc(disks, func(disk PointDataDisk) bool { return disk.ID == diskID })
		if index < 0 {
			return File{}, 0, ErrDataDiskMissing
		}
		name, capacity = DataDiskName(diskID), disks[index].SizeGiB<<30
		if _, indexed := m.ChunkedDataDisks[diskID]; indexed {
			name = dataDiskIndexName(diskID)
		}
	}
	for _, file := range m.Files {
		if file.Name == name {
			return file, capacity, nil
		}
	}
	return File{}, 0, ErrIntegrity
}

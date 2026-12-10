package storage

import "testing"

func TestLocalDatastoreImportRejectsDuplicateFilesystemUUID(t *testing.T) {
	const unique = "cc929a58-4e91-4c72-ac24-6c4585a7c996"
	const duplicate = "255485e3-48bd-47c6-8ca6-52cf61578102"
	blocks := []zfsBlockDevice{
		{Path: "/dev/sdb", Children: []zfsBlockDevice{
			{Path: "/dev/sdb1", UUID: unique},
			{Path: "/dev/sdb2", UUID: duplicate},
		}},
		{Path: "/dev/sdc", Children: []zfsBlockDevice{
			{Path: "/dev/sdc1", UUID: duplicate},
			{Path: "/dev/sdb1", UUID: unique},
		}},
		{Path: "/dev/sdb2", UUID: duplicate},
	}
	devices := make(map[string]string)
	recordLocalFilesystemUUIDs(blocks, devices)
	if devices[unique] != "/dev/sdb1" {
		t.Fatalf("the same partition appeared twice in the tree: %q", devices[unique])
	}
	if devices[duplicate] != "" {
		t.Fatalf("cloned file systems share a UUID: %q", devices[duplicate])
	}
}

package compute

import (
	"strings"
	"unicode"

	"virtualization-platform/storage-engine"
)

// StoragePolicyAssignment is the policy revision captured for a system disk.
type StoragePolicyAssignment struct {
	ID          string                       `json:"id"`
	Revision    int64                        `json:"revision"`
	Name        string                       `json:"name"`
	Constraints storage.VMStorageConstraints `json:"constraints"`
}

func ValidStoragePolicyName(name string) bool {
	return name != "" && name == strings.TrimSpace(name) && len(name) <= 80 && strings.IndexFunc(name, unicode.IsControl) == -1
}

func (a StoragePolicyAssignment) Valid() bool {
	return ValidID(a.ID) && a.Revision > 0 && ValidStoragePolicyName(a.Name) && a.Constraints.Valid()
}

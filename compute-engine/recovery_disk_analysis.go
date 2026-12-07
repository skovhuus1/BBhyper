package compute

import "errors"

var ErrRecoveryAnalysisUnavailable = errors.New("recovery disk analysis is unavailable")

type RecoveryDiskAnalysisRequest struct {
	VMID     string `json:"vmId"`
	DiskID   string `json:"diskId,omitempty"`
	Revision string `json:"revision"`
}

// RecoveryDiskAnalysisResult carries the outcome from the local Compute worker.
type RecoveryDiskAnalysisResult struct {
	Report        *RecoveryDiskAnalysis `json:"report,omitempty"`
	SourceChanged bool                  `json:"sourceChanged,omitempty"`
}

func (r RecoveryDiskAnalysisRequest) Valid() bool {
	return ValidID(r.VMID) && (r.DiskID == "" || ValidID(r.DiskID)) && ValidMediaDigest(r.Revision)
}

type RecoveryDiskAnalysis struct {
	Source       RecoveryDiskAnalysisRequest `json:"source"`
	Header       string                      `json:"header"`
	Check        string                      `json:"check"`
	Version      uint32                      `json:"version,omitempty"`
	VirtualBytes uint64                      `json:"virtualBytes,omitempty"`
	BackingName  string                      `json:"backingName,omitempty"`
	Dirty        bool                        `json:"dirty,omitempty"`
	Corrupt      bool                        `json:"corrupt,omitempty"`
	Corruptions  uint64                      `json:"corruptions,omitempty"`
	Leaks        uint64                      `json:"leaks,omitempty"`
	Partitions   *RecoveryPartitionTable     `json:"partitions,omitempty"`
}

func (r RecoveryDiskAnalysis) ValidFor(source RecoveryDiskAnalysisRequest) bool {
	if !source.Valid() || r.Source != source || r.BackingName != recoveryBackingDisplayName(r.BackingName) ||
		len(r.BackingName) > 1023 || r.BackingName != "" && r.Header != "requires-backing" {
		return false
	}
	if r.Partitions != nil && (r.Header != "standalone" ||
		r.Check != "consistent" && r.Check != "leaked-clusters" || !r.Partitions.valid(r.VirtualBytes)) {
		return false
	}
	switch r.Header {
	case "invalid":
		return r.Check == "not-run" && r.Corruptions == 0 && r.Leaks == 0
	case "requires-backing", "encrypted", "external-data", "unsupported-features":
		return (r.Version == 2 || r.Version == 3) && r.VirtualBytes > 0 &&
			r.Check == "not-run" && r.Corruptions == 0 && r.Leaks == 0
	case "standalone":
		if (r.Version != 2 && r.Version != 3) || r.VirtualBytes == 0 {
			return false
		}
		switch r.Check {
		case "consistent", "unavailable":
			return r.Corruptions == 0 && r.Leaks == 0
		case "leaked-clusters":
			return r.Corruptions == 0 && r.Leaks > 0
		case "corrupted":
			return r.Corruptions > 0
		}
	}
	return false
}

package agent

// VMHostStorage reports the filesystem that holds local VM state files.
type VMHostStorage struct {
	CapacityBytes int64 `json:"capacityBytes"`
	UsedBytes     int64 `json:"usedBytes"`
	FreeBytes     int64 `json:"freeBytes"`
}

func (s VMHostStorage) valid() bool {
	return s.CapacityBytes > 0 && s.UsedBytes >= 0 && s.UsedBytes <= s.CapacityBytes &&
		s.FreeBytes >= 0 && s.FreeBytes <= s.CapacityBytes-s.UsedBytes
}

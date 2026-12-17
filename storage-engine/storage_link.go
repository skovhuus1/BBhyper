package storage

import "regexp"

var linkName = regexp.MustCompile("^[a-z][a-z0-9_-]{0,47}$")

type StorageLink struct {
	Health   string `json:"health,omitempty"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	State    string `json:"state"`
	Capacity uint64 `json:"capacityBytes"`
	Free     uint64 `json:"freeBytes"`
}

func (s StorageLink) Valid() bool {
	if s.Health != "" && (s.Protocol != "rbd" || s.State != "online" || (s.Health != "ok" && s.Health != "warning" && s.Health != "error" && s.Health != "unknown")) {
		return false
	}
	if !linkName.MatchString(s.Name) {
		return false
	}
	switch s.Protocol {
	case "nfs", "smb", "iscsi", "fc", "rbd":
	default:
		return false
	}
	switch s.State {
	case "online":
		return s.Capacity > 0 && s.Free <= s.Capacity
	case "changed", "unavailable":
		return s.Free == 0 && s.Capacity == 0
	}
	return false
}

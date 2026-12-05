package compute

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// VMStartDependencies is comparable like the enclosing VM definition. The
// stored JSON contains an array of VM IDs in canonical order.
type VMStartDependencies string

func (d VMStartDependencies) IDs() []string {
	if d == "" {
		return nil
	}
	return strings.Split(string(d), "\n")
}

func (d VMStartDependencies) valid() bool {
	previous := ""
	for _, id := range d.IDs() {
		if !ValidID(id) || id <= previous {
			return false
		}
		previous = id
	}
	return true
}

func (d VMStartDependencies) MarshalJSON() ([]byte, error) {
	if d == "" {
		return []byte("[]"), nil
	}
	return json.Marshal(d.IDs())
}

func (d *VMStartDependencies) UnmarshalJSON(raw []byte) error {
	var ids []string
	if err := json.Unmarshal(raw, &ids); err != nil {
		return err
	}
	slices.Sort(ids)
	for index, id := range ids {
		if !ValidID(id) || index > 0 && ids[index-1] == id {
			return errors.New("invalid VM startup dependency")
		}
	}
	*d = VMStartDependencies(strings.Join(ids, "\n"))
	return nil
}

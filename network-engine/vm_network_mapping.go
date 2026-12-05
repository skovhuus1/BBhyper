package network

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
)

// Keep space on the Q35 PCI bus for storage, the console and other devices.
const MaxAdditionalNetworkAdapterSlot = 15

// VMNetworkMapping assigns a destination port group to an existing adapter
// slot. VLAN zero explicitly leaves that adapter disconnected.
type VMNetworkMapping struct {
	Slot       uint8  `json:"slot"`
	VLAN       uint16 `json:"vlan"`
	Generation string `json:"generation,omitempty"`
}

// VMNetworkMappings stores canonical JSON so it can also be compared in a
// durable job's request and receipt.
type VMNetworkMappings string

func NewVMNetworkMappings(items []VMNetworkMapping) (VMNetworkMappings, error) {
	if len(items) == 0 {
		return "", nil
	}
	items = slices.Clone(items)
	slices.SortFunc(items, func(a, b VMNetworkMapping) int { return int(a.Slot) - int(b.Slot) })
	var previous uint8
	for _, mapping := range items {
		if mapping.Slot <= previous || mapping.Slot > MaxAdditionalNetworkAdapterSlot || mapping.VLAN > MaxVLAN ||
			(mapping.VLAN == 0 && mapping.Generation != "") || (mapping.VLAN != 0 && !ValidRevision(mapping.Generation)) {
			return "", errors.New("invalid VM network mapping")
		}
		previous = mapping.Slot
	}
	data, err := json.Marshal(items)
	return VMNetworkMappings(data), err
}

func (mappings VMNetworkMappings) Items() []VMNetworkMapping {
	if mappings == "" {
		return nil
	}
	var result []VMNetworkMapping
	_ = json.Unmarshal([]byte(mappings), &result)
	return result
}

func (mappings VMNetworkMappings) Valid() bool {
	canonical, err := NewVMNetworkMappings(mappings.Items())
	return err == nil && canonical == mappings
}

func (mappings VMNetworkMappings) MarshalJSON() ([]byte, error) {
	if mappings == "" {
		return []byte("[]"), nil
	}
	return []byte(mappings), nil
}

func (mappings *VMNetworkMappings) UnmarshalJSON(raw []byte) error {
	var items []VMNetworkMapping
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&items); err != nil {
		return err
	}
	canonical, err := NewVMNetworkMappings(items)
	if err == nil {
		*mappings = canonical
	}
	return err
}

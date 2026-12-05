package compute

import (
	"bytes"
	"encoding/json"
	"slices"

	"virtualization-platform/network-engine"
)

const maxOVFNetworkAdapters = network.MaxAdditionalNetworkAdapterSlot + 1

type OVFNetworkAdapter struct {
	Slot          uint8      `json:"slot"`
	SourceNetwork string     `json:"sourceNetwork,omitempty"`
	Model         VMNICModel `json:"model,omitempty"`
}

// OVFNetworkAdapters keeps preview requests comparable while encoding a list.
type OVFNetworkAdapters string

func newOVFNetworkAdapters(items []OVFNetworkAdapter) (OVFNetworkAdapters, error) {
	if len(items) == 0 {
		return "", nil
	}
	items = slices.Clone(items)
	slices.SortFunc(items, func(a, b OVFNetworkAdapter) int { return int(a.Slot) - int(b.Slot) })
	var previous uint8
	for _, adapter := range items {
		if adapter.Slot <= previous || adapter.Slot > network.MaxAdditionalNetworkAdapterSlot ||
			!adapter.Model.Valid() || !isoText(adapter.SourceNetwork, 255) {
			return "", errOVFLayout
		}
		previous = adapter.Slot
	}
	raw, err := json.Marshal(items)
	return OVFNetworkAdapters(raw), err
}

func (adapters OVFNetworkAdapters) Items() []OVFNetworkAdapter {
	if adapters == "" {
		return nil
	}
	var result []OVFNetworkAdapter
	_ = json.Unmarshal([]byte(adapters), &result)
	return result
}

func (adapters OVFNetworkAdapters) Valid() bool {
	canonical, err := newOVFNetworkAdapters(adapters.Items())
	return err == nil && canonical == adapters
}

func (adapters OVFNetworkAdapters) MarshalJSON() ([]byte, error) {
	if adapters == "" {
		return []byte("[]"), nil
	}
	return []byte(adapters), nil
}

func (adapters *OVFNetworkAdapters) UnmarshalJSON(data []byte) error {
	var items []OVFNetworkAdapter
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&items); err != nil {
		return err
	}
	canonical, err := newOVFNetworkAdapters(items)
	if err == nil {
		*adapters = canonical
	}
	return err
}

func (adapters OVFNetworkAdapters) configuration(mappings network.VMNetworkMappings) (VMAdditionalNetworkAdapters, error) {
	items := adapters.Items()
	configuration := make([]VMNetworkAdapter, len(items))
	for index, adapter := range items {
		configuration[index] = VMNetworkAdapter{VMPort: network.VMPort{Slot: adapter.Slot}, Model: adapter.Model}
	}
	canonical, err := NewVMAdditionalNetworkAdapters(configuration)
	if err != nil {
		return "", err
	}
	return restoreAdapterNetworks(canonical, mappings)
}

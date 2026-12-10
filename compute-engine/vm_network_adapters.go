package compute

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/network-engine"
	"virtualization-platform/storage-engine"
)

type VMNetworkAdapter struct {
	network.VMPort
	Model VMNICModel `json:"model,omitempty"`
}

func (adapter VMNetworkAdapter) Connected() bool { return adapter.VLAN != 0 }

func (adapter VMNetworkAdapter) ValidAdditional() bool {
	if adapter.Slot == 0 || adapter.Slot > network.MaxAdditionalNetworkAdapterSlot || !adapter.Model.Valid() {
		return false
	}
	if adapter.Connected() {
		return adapter.VMPort.Valid()
	}
	return adapter.Generation == "" && adapter.EgressKBps <= network.MaxGuestEgressKBps && adapter.Policy.Valid()
}

// VMAdditionalNetworkAdapters keeps the definition comparable and stores
// adapters in slot order so revisions do not depend on map iteration.
type VMAdditionalNetworkAdapters string

var errRestoreNetworkMapping = errors.New("the selected network mappings do not match the saved VM adapters")

func NewVMAdditionalNetworkAdapters(adapters []VMNetworkAdapter) (VMAdditionalNetworkAdapters, error) {
	adapters = slices.Clone(adapters)
	slices.SortFunc(adapters, func(left, right VMNetworkAdapter) int { return int(left.Slot) - int(right.Slot) })
	if !ValidAdditionalNetworkAdapters(adapters) {
		return "", errors.New("invalid additional VM network adapters")
	}
	if len(adapters) == 0 {
		return "", nil
	}
	data, err := json.Marshal(adapters)
	return VMAdditionalNetworkAdapters(data), err
}

func (adapters VMAdditionalNetworkAdapters) Items() []VMNetworkAdapter {
	if adapters == "" {
		return nil
	}
	var result []VMNetworkAdapter
	_ = json.Unmarshal([]byte(adapters), &result)
	return result
}

func (adapters VMAdditionalNetworkAdapters) Valid() bool {
	normalized, err := NewVMAdditionalNetworkAdapters(adapters.Items())
	return err == nil && normalized == adapters
}

func (adapters VMAdditionalNetworkAdapters) MarshalJSON() ([]byte, error) {
	if adapters == "" {
		return []byte("[]"), nil
	}
	return []byte(adapters), nil
}

func (adapters *VMAdditionalNetworkAdapters) UnmarshalJSON(data []byte) error {
	var items []VMNetworkAdapter
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&items); err != nil {
		return err
	}
	normalized, err := NewVMAdditionalNetworkAdapters(items)
	if err == nil {
		*adapters = normalized
	}
	return err
}

func restoreAdapterNetworks(configuration VMAdditionalNetworkAdapters, selected network.VMNetworkMappings) (VMAdditionalNetworkAdapters, error) {
	adapters := configuration.Items()
	if selected == "" {
		for index := range adapters {
			adapters[index].VLAN, adapters[index].Generation = 0, ""
		}
		return NewVMAdditionalNetworkAdapters(adapters)
	}
	mappings := selected.Items()
	if !selected.Valid() || len(mappings) != len(adapters) {
		return "", errRestoreNetworkMapping
	}
	for index, mapping := range mappings {
		if mapping.Slot != adapters[index].Slot {
			return "", errRestoreNetworkMapping
		}
		adapters[index].VLAN, adapters[index].Generation = mapping.VLAN, mapping.Generation
	}
	return NewVMAdditionalNetworkAdapters(adapters)
}

func (d Definition) CheckNetworkGroups(directory string) error {
	for _, adapter := range d.NetworkAdapters() {
		if adapter.Connected() {
			if err := network.CheckVMGroup(directory, adapter.VLAN, adapter.Generation); err != nil {
				return err
			}
		}
	}
	return nil
}

func ValidAdditionalNetworkAdapters(adapters []VMNetworkAdapter) bool {
	var last uint8
	for _, adapter := range adapters {
		if adapter.Slot <= last || !adapter.ValidAdditional() {
			return false
		}
		last = adapter.Slot
	}
	return true
}

func (d Definition) HasConnectedNetworkAdapters() bool {
	return slices.ContainsFunc(d.NetworkAdapters(), VMNetworkAdapter.Connected)
}

func (d Definition) NetworkAdapters() []VMNetworkAdapter {
	additional := d.AdditionalNetworkAdapters.Items()
	if d.NetworkVLAN == 0 {
		return additional
	}
	primary := VMNetworkAdapter{
		VMPort: network.VMPort{
			VLAN: d.NetworkVLAN, Generation: d.NetworkGeneration,
			EgressKBps: d.NetworkEgressKBps, Policy: d.GuestPolicy,
		},
		Model: d.NICModel,
	}
	return append([]VMNetworkAdapter{primary}, additional...)
}

func (d *Definition) SetAdditionalNetworkAdapters(adapters VMAdditionalNetworkAdapters) {
	d.AdditionalNetworkAdapters = adapters
	if d.Version == DisconnectedDataDisksVersion {
		return
	}
	if adapters != "" {
		d.Version = MultipleNetworkAdaptersVersion
		return
	}
	if d.Version != MultipleNetworkAdaptersVersion {
		return
	}
	switch {
	case d.GuestPolicy != (network.GuestPolicy{}):
		d.Version = GuestPolicyVersion
	case d.Ownership != (cluster.Claim{}):
		d.Version = ClusterVersion
	case d.ZFSVolume != (storage.VMVolumeRef{}):
		d.Version = ZFSVolumeVersion
	default:
		d.Version = Version
	}
}

package compute

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
)

var migrationInterfaceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$`)

var (
	ErrLiveMigrationNetworkAddress = errors.New("the configured migration address is unavailable on the selected interface")
	ErrLiveMigrationNetworkVLAN    = errors.New("the migration interface VLAN differs from the configured VLAN")
	ErrLiveMigrationNetworkMTU     = errors.New("the migration interface MTU differs from the configured MTU")
	ErrLiveMigrationNetworkDown    = errors.New("the destination did not answer on the dedicated migration network")
)

// LiveMigrationNetworkEndpoint is configured for one enrolled agent identity.
// VLAN zero selects a link without a Linux 802.1Q VLAN device.
type LiveMigrationNetworkEndpoint struct {
	Address   netip.Addr `json:"address"`
	Interface string     `json:"interface"`
	VLAN      uint16     `json:"vlan"`
	MTU       uint16     `json:"mtu"`
}

func (endpoint LiveMigrationNetworkEndpoint) Valid() bool {
	return validLiveMigrationAddress(endpoint.Address) && migrationInterfaceName.MatchString(endpoint.Interface) &&
		endpoint.VLAN <= 4094 && endpoint.MTU >= 576 && (endpoint.Address.Is4() || endpoint.MTU >= 1280)
}

type LiveMigrationNetwork struct {
	Source      LiveMigrationNetworkEndpoint `json:"source"`
	Destination LiveMigrationNetworkEndpoint `json:"destination"`
}

func (network LiveMigrationNetwork) Valid() bool {
	return network.Source.Valid() && network.Destination.Valid() &&
		ValidLiveMigrationPeerAddresses(network.Source.Address, network.Destination.Address) &&
		network.Source.VLAN == network.Destination.VLAN && network.Source.MTU == network.Destination.MTU
}

func (network LiveMigrationNetwork) Matches(source, destination netip.Addr) bool {
	return network.Valid() && network.Source.Address == source && network.Destination.Address == destination
}

type LiveMigrationNetworkCheck struct {
	Preparation LiveMigrationPreparation `json:"preparation"`
	Network     LiveMigrationNetwork     `json:"network"`
}

func (check LiveMigrationNetworkCheck) Valid() bool {
	return check.Preparation.Valid() && check.Network.Valid()
}

func (check LiveMigrationNetworkCheck) binding() [sha256.Size]byte {
	encoded, _ := json.Marshal(check)
	return sha256.Sum256(append([]byte("BBHyper migration network check v1\n"), encoded...))
}

func (check LiveMigrationNetworkCheck) Binding() string {
	binding := check.binding()
	return hex.EncodeToString(binding[:])
}

func (check LiveMigrationNetworkCheck) ValidOffer(offer LiveMigrationPeerOffer) bool {
	return check.Valid() && offer.matches(check.Network.Destination.Address, check.Binding())
}

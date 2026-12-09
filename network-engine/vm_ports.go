package network

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
)

var vmID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// VMPort configures a guest TAP on one of the VM's stable adapter slots.
type VMPort struct {
	Slot       uint8       `json:"slot"`
	VLAN       uint16      `json:"vlan"`
	Generation string      `json:"generation,omitempty"`
	EgressKBps uint32      `json:"egressKBps,omitempty"`
	Policy     GuestPolicy `json:"policy,omitzero"`
}

func (port VMPort) Valid() bool {
	return port.VLAN != 0 && port.VLAN <= MaxVLAN &&
		((port.Slot == 0 && port.Generation == "") || ValidRevision(port.Generation)) &&
		port.EgressKBps <= MaxGuestEgressKBps && port.Policy.Valid()
}

// VMPortID preserves the deployed identity of slot zero. Other slots get their
// own deterministic identity for the TAP, MAC, Open vSwitch and traffic rules.
func VMPortID(vmID string, slot uint8) string {
	if slot == 0 {
		return vmID
	}
	digest := sha256.Sum256(fmt.Appendf(nil, "bbhyper-vm-port:%s:%d", vmID, slot))
	digest[6] = digest[6]&0x0f | 0x80
	digest[8] = digest[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", digest[:4], digest[4:6], digest[6:8], digest[8:10], digest[10:16])
}

func validateVMPorts(ports []VMPort) error {
	var seen [256]bool
	for _, port := range ports {
		if !port.Valid() || seen[port.Slot] {
			return errors.New("invalid or duplicate VM network adapter")
		}
		seen[port.Slot] = true
	}
	return nil
}

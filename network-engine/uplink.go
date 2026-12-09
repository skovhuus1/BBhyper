package network

import (
	"errors"
	"net"
	"regexp"
	"slices"
)

const MaxUplinkVLANs = 64

var (
	ErrUplinkProtected    = errors.New("the device is reserved for host networking or belongs to another switch")
	ErrUplinkChanged      = errors.New("the uplink or its port groups changed after preview")
	ErrUplinkVLANInUse    = errors.New("the VLAN already has an external path on this switch")
	ErrUplinkDefaultInUse = errors.New("another uplink is already the default LAN")
	ErrUplinkUnsupported  = errors.New("the host network configuration cannot be verified")
	ErrUplinkUnconfirmed  = errors.New("the uplink rollback could not be verified")
)

var uplinkName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$`)
var uplinkOperation = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

type UplinkChange struct {
	Interface  string   `json:"interface"`
	VLANs      []uint16 `json:"vlans,omitempty"`
	Remove     bool     `json:"remove,omitempty"`
	Untagged   bool     `json:"untagged,omitempty"`
	LANDefault bool     `json:"lanDefault,omitempty"`
}

func (change UplinkChange) Valid() bool {
	if !uplinkName.MatchString(change.Interface) {
		return false
	}
	if change.Remove {
		return len(change.VLANs) == 0 && !change.Untagged && !change.LANDefault
	}
	if len(change.VLANs) == 0 || len(change.VLANs) > MaxUplinkVLANs ||
		((change.Untagged || change.LANDefault) && len(change.VLANs) != 1) {
		return false
	}
	var last uint16
	for _, vlan := range change.VLANs {
		if vlan < 2 || vlan <= last || vlan > MaxVLAN {
			return false
		}
		last = vlan
	}
	return true
}

type UplinkDevice struct {
	Interface string `json:"interface"`
	MAC       string `json:"mac"`
	Index     int    `json:"index"`
	MTU       int    `json:"mtu"`
}

func (device UplinkDevice) Valid() bool {
	mac, err := net.ParseMAC(device.MAC)
	return uplinkName.MatchString(device.Interface) && device.Index > 0 && device.MTU >= 68 && device.MTU <= 65535 &&
		err == nil && len(mac) == 6 && mac[0]&1 == 0 && mac.String() == device.MAC && device.MAC != "00:00:00:00:00:00"
}

type UplinkVLAN struct {
	VLAN       uint16 `json:"vlan"`
	Generation string `json:"generation"`
}

type UplinkBinding struct {
	Operation  string       `json:"operation"`
	Groups     []UplinkVLAN `json:"groups"`
	Untagged   bool         `json:"untagged,omitempty"`
	LANDefault bool         `json:"lanDefault,omitempty"`
}

func (binding UplinkBinding) Valid() bool {
	if !uplinkOperation.MatchString(binding.Operation) || len(binding.Groups) == 0 || len(binding.Groups) > MaxUplinkVLANs ||
		((binding.Untagged || binding.LANDefault) && len(binding.Groups) != 1) {
		return false
	}
	var last uint16
	for _, group := range binding.Groups {
		if group.VLAN < 2 || group.VLAN <= last || group.VLAN > MaxVLAN || !ValidRevision(group.Generation) {
			return false
		}
		last = group.VLAN
	}
	return true
}

func sameUplink(a, b *UplinkBinding) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Operation == b.Operation && a.Untagged == b.Untagged && a.LANDefault == b.LANDefault && slices.Equal(a.Groups, b.Groups)
}

type UplinkPlan struct {
	Device UplinkDevice   `json:"device"`
	Before *UplinkBinding `json:"before,omitempty"`
	After  *UplinkBinding `json:"after,omitempty"`
}

func (plan UplinkPlan) Valid() bool {
	return plan.Device.Valid() && (plan.Before != nil || plan.After != nil) &&
		(plan.Before == nil || plan.Before.Valid()) && (plan.After == nil || plan.After.Valid()) &&
		(plan.Before == nil || plan.After == nil || plan.Before.Operation != plan.After.Operation || sameUplink(plan.Before, plan.After))
}

func (plan UplinkPlan) Equal(other UplinkPlan) bool {
	return plan.Device == other.Device && sameUplink(plan.Before, other.Before) && sameUplink(plan.After, other.After)
}

func (plan UplinkPlan) Matches(operation string, change UplinkChange) bool {
	if !plan.Valid() || !change.Valid() || plan.Device.Interface != change.Interface {
		return false
	}
	if change.Remove {
		return plan.After == nil
	}
	if plan.After == nil || plan.After.Operation != operation || len(plan.After.Groups) != len(change.VLANs) ||
		plan.After.Untagged != change.Untagged || plan.After.LANDefault != change.LANDefault {
		return false
	}
	for i, configured := range plan.After.Groups {
		if configured.VLAN != change.VLANs[i] {
			return false
		}
	}
	return true
}

type UplinkObservation struct {
	Device    UplinkDevice         `json:"device"`
	Binding   *UplinkBinding       `json:"binding,omitempty"`
	LinkUp    bool                 `json:"linkUp"`
	Blocked   string               `json:"blocked,omitempty"`
	SpeedMbps uint32               `json:"speedMbps,omitempty"`
	Duplex    string               `json:"duplex,omitempty"`
	Traffic   *UplinkTrafficSample `json:"traffic,omitempty"`
}

type UplinkTrafficSample struct {
	SampledAtMillis int64  `json:"sampledAtMillis"`
	ReceiveBytes    uint64 `json:"receiveBytes,string"`
	SendBytes       uint64 `json:"sendBytes,string"`
}

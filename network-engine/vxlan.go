package network

import (
	"errors"
	"net/netip"
	"strings"
	"unicode"
)

const MaxVNI = 1<<24 - 1

var ErrVXLANRejected = errors.New("VXLAN change rejected")

type VXLAN struct {
	VNI   uint32     `json:"vni"`
	Local netip.Addr `json:"local"`
	Peer  netip.Addr `json:"peer"`
}

func (v VXLAN) Valid() bool {
	return v.VNI > 0 && v.VNI <= MaxVNI && v.Local != v.Peer &&
		v.Local.Is4() == v.Peer.Is4() && tunnelAddress(v.Local) && tunnelAddress(v.Peer)
}

func tunnelAddress(addr netip.Addr) bool {
	return addr.IsGlobalUnicast() && !addr.Is4In6() && addr.Zone() == ""
}

type VXLANPlan struct {
	VLAN       uint16 `json:"vlan"`
	Generation string `json:"generation"`
	Before     *VXLAN `json:"before"`
	After      *VXLAN `json:"after"`
}

func (plan VXLANPlan) Valid() bool {
	return plan.VLAN > 1 && plan.VLAN <= MaxVLAN && ValidRevision(plan.Generation) &&
		(plan.Before != nil || plan.After != nil) &&
		(plan.Before == nil || plan.Before.Valid()) && (plan.After == nil || plan.After.Valid())
}

func (plan VXLANPlan) Inverse() VXLANPlan {
	plan.Before, plan.After = plan.After, plan.Before
	return plan
}

func (plan VXLANPlan) Equal(other VXLANPlan) bool {
	return plan.VLAN == other.VLAN && plan.Generation == other.Generation &&
		sameVXLAN(plan.Before, other.Before) && sameVXLAN(plan.After, other.After)
}

func (plan VXLANPlan) MatchesDesired(vlan uint16, desired *VXLAN) bool {
	return plan.Valid() && plan.VLAN == vlan && sameVXLAN(plan.After, desired)
}

type VXLANUnderlay struct {
	Interface string `json:"interface"`
	MTU       int    `json:"mtu"`
	LinkDown  bool   `json:"linkDown,omitempty"`
}

func (u VXLANUnderlay) valid() bool {
	return len(u.Interface) > 0 && len(u.Interface) <= 15 &&
		strings.IndexFunc(u.Interface, unicode.IsControl) < 0 && u.MTU > 0
}

func (v VXLAN) underlayMTU() int {
	if v.Local.Is6() {
		return 1570
	}
	return 1550
}

type VXLANPreview struct {
	VXLANPlan
	Underlay *VXLANUnderlay `json:"underlay,omitempty"`
}

func (p VXLANPreview) ValidUnderlay() bool {
	if p.After == nil {
		return p.Underlay == nil
	}
	return p.Underlay != nil && p.Underlay.valid() && !p.Underlay.LinkDown && p.Underlay.MTU >= p.After.underlayMTU()
}

const (
	VXLANAbsent        = "absent"
	VXLANReady         = "ready"
	VXLANPortFault     = "port_fault"
	VXLANUnderlayFault = "underlay_fault"
)

type VXLANObservation struct {
	VLAN       uint16         `json:"vlan"`
	Generation string         `json:"generation,omitempty"`
	State      string         `json:"state"`
	Binding    *VXLAN         `json:"binding,omitempty"`
	Underlay   *VXLANUnderlay `json:"underlay,omitempty"`
	RxPackets  *uint64        `json:"rxPackets,string,omitempty"`
	TxPackets  *uint64        `json:"txPackets,string,omitempty"`
}

func (o VXLANObservation) Valid() bool {
	if o.VLAN < 2 || o.VLAN > MaxVLAN {
		return false
	}
	if o.State == VXLANAbsent {
		return o.Binding == nil && o.Underlay == nil && o.RxPackets == nil && o.TxPackets == nil &&
			(o.Generation == "" || ValidRevision(o.Generation))
	}
	if o.Binding == nil || !o.Binding.Valid() || !ValidRevision(o.Generation) || (o.Underlay != nil && !o.Underlay.valid()) {
		return false
	}
	switch o.State {
	case VXLANReady:
		return o.Underlay != nil && !o.Underlay.LinkDown && o.Underlay.MTU >= o.Binding.underlayMTU()
	case VXLANPortFault:
		return o.Underlay == nil
	case VXLANUnderlayFault:
		return o.Underlay == nil || o.Underlay.LinkDown || o.Underlay.MTU < o.Binding.underlayMTU()
	}
	return false
}

func (plan VXLANPlan) Confirmed(observation VXLANObservation) bool {
	if !observation.Valid() || observation.VLAN != plan.VLAN {
		return false
	}
	if plan.After == nil {
		return observation.State == VXLANAbsent
	}
	return observation.State == VXLANReady && observation.Generation == plan.Generation &&
		sameVXLAN(observation.Binding, plan.After)
}

func sameVXLAN(a, b *VXLAN) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

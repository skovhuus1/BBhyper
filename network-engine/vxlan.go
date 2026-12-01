package network

import (
	"net/netip"
)

const MaxVNI = 1<<24 - 1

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

type VXLANUnderlay struct {
	Interface string `json:"interface"`
	MTU       int    `json:"mtu"`
}

type VXLANPreview struct {
	VXLANPlan
	Underlay *VXLANUnderlay `json:"underlay,omitempty"`
}

func sameVXLAN(a, b *VXLAN) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

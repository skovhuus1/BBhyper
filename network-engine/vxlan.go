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
}

type VXLANPreview struct {
	VXLANPlan
	Underlay *VXLANUnderlay `json:"underlay,omitempty"`
}

func (p VXLANPreview) ValidUnderlay() bool {
	if p.After == nil {
		return p.Underlay == nil
	}
	minimum := 1550
	if p.After.Local.Is6() {
		minimum = 1570
	}
	return p.Underlay != nil && len(p.Underlay.Interface) > 0 && len(p.Underlay.Interface) <= 15 &&
		strings.IndexFunc(p.Underlay.Interface, unicode.IsControl) < 0 && p.Underlay.MTU >= minimum
}

func sameVXLAN(a, b *VXLAN) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

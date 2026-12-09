package network

import "errors"

var (
	ErrInvalidPortMirror         = errors.New("select an adapter on each of two different VMs")
	ErrPortMirrorChanged         = errors.New("the VM network ports have changed since preview")
	ErrPortMirrorConflict        = errors.New("one of the selected adapters or the identifier is in use by another mirror")
	ErrPortMirrorPortUnavailable = errors.New("the VM adapter is not forwarding on this host")
	ErrPortMirrorStopped         = errors.New("this mirror session has already been stopped")
)

// PortMirror selects two adapters on the same host. The analysis adapter is
// dedicated to receiving copies for the lifetime of the mirror.
type PortMirror struct {
	ID           string `json:"id"`
	SourceVM     string `json:"sourceVM"`
	SourceSlot   uint8  `json:"sourceSlot"`
	AnalyzerVM   string `json:"analyzerVM"`
	AnalyzerSlot uint8  `json:"analyzerSlot"`
}

func (m PortMirror) Valid() bool {
	return vmID.MatchString(m.ID) && vmID.MatchString(m.SourceVM) && vmID.MatchString(m.AnalyzerVM) &&
		m.SourceVM != m.AnalyzerVM && m.SourceSlot <= MaxAdditionalNetworkAdapterSlot &&
		m.AnalyzerSlot <= MaxAdditionalNetworkAdapterSlot
}

// PortMirrorPlan binds an approval to the current switch ports and VLANs.
type PortMirrorPlan struct {
	PortMirror
	SourcePort   string `json:"sourcePort"`
	AnalyzerPort string `json:"analyzerPort"`
	SourceVLAN   uint16 `json:"sourceVlan"`
	AnalyzerVLAN uint16 `json:"analyzerVlan"`
}

func (p PortMirrorPlan) Valid() bool {
	return p.PortMirror.Valid() && vmID.MatchString(p.SourcePort) && vmID.MatchString(p.AnalyzerPort) &&
		p.SourcePort != p.AnalyzerPort && p.SourceVLAN > 0 && p.SourceVLAN <= MaxVLAN &&
		p.AnalyzerVLAN > 0 && p.AnalyzerVLAN <= MaxVLAN
}

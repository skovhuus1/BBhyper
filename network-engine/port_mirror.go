package network

// PortMirror selects two adapters on the same host. The analysis adapter is
// dedicated to receiving copies for the lifetime of the mirror.
type PortMirror struct {
	ID           string `json:"id"`
	SourceVM     string `json:"sourceVM"`
	SourceSlot   uint8  `json:"sourceSlot"`
	AnalyzerVM   string `json:"analyzerVM"`
	AnalyzerSlot uint8  `json:"analyzerSlot"`
}

// PortMirrorPlan binds an approval to the current switch ports and source VLAN.
type PortMirrorPlan struct {
	PortMirror
	SourcePort   string `json:"sourcePort"`
	AnalyzerPort string `json:"analyzerPort"`
	SourceVLAN   uint16 `json:"sourceVlan"`
}

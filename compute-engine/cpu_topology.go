package compute

import "fmt"

type CPUTopology struct {
	Sockets uint16 `json:"sockets"`
	Cores   uint16 `json:"cores"`
	Threads uint16 `json:"threads"`
}

func (topology CPUTopology) Count() uint64 {
	return uint64(topology.Sockets) * uint64(topology.Cores) * uint64(topology.Threads)
}

func (topology CPUTopology) Valid(vcpus uint) bool {
	return topology == (CPUTopology{}) || (topology.Count() > 0 && topology.Count() == uint64(vcpus))
}

func (topology CPUTopology) qemuSMP(vcpus uint) string {
	if topology == (CPUTopology{}) {
		return fmt.Sprint(vcpus)
	}
	return fmt.Sprintf("%d,sockets=%d,cores=%d,threads=%d", vcpus, topology.Sockets, topology.Cores, topology.Threads)
}

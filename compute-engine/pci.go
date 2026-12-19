package compute

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

const pciDirectory = "/etc/bbhyper/pci"

var pciAddress = regexp.MustCompile("^[0-9a-f]{4}:[0-9a-f]{2}:[01][0-9a-f]\\.[0-7]$")
var errPCIReservation = errors.New("check the dedicated PCI reservation before changing the VM")

// PCIObservation describes the saved reservation, not the state of a guest driver.
// Older agents omit this observation entirely.
type PCIObservation struct {
	Kind   string  `json:"kind"`
	Device string  `json:"device,omitempty"`
	Group  *uint32 `json:"group,omitempty"`
}

func (p PCIObservation) Valid() bool {
	switch p.Kind {
	case "gpu", "vf":
		return p.Group != nil && pciAddress.MatchString(p.Device)
	case "vgpu":
		return p.Group != nil && ValidID(p.Device)
	case "none", "unknown":
		return p.Group == nil && p.Device == ""
	}
	return false
}

func ObservePCI(id string) *PCIObservation {
	return observePCI(pciDirectory, id)
}

func observePCI(dir, id string) *PCIObservation {
	unknown := &PCIObservation{Kind: "unknown"}
	if !ValidID(id) {
		return unknown
	}
	file := filepath.Join(dir, id+".json")
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return &PCIObservation{Kind: "none"}
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return unknown
	}
	data, err := os.ReadFile(file)
	var p PCIObservation
	if err != nil || json.Unmarshal(data, &p) != nil || !p.Valid() || p.Group == nil {
		return unknown
	}
	return &p
}

func HasPCIReservation(id string) bool {
	if !ValidID(id) {
		return true
	}
	_, err := os.Lstat(filepath.Join(pciDirectory, id+".json"))
	return !errors.Is(err, os.ErrNotExist)
}
func pciArguments(d Definition, dir, group string) ([]string, error) {
	path := filepath.Join(dir, d.ID+".json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && group == "" {
		return nil, nil
	}
	var r struct {
		Device, Kind string
		Group        *uint32
	}
	if err != nil || json.Unmarshal(data, &r) != nil || r.Group == nil || strconv.FormatUint(uint64(*r.Group), 10) != group || d.Clustered() || d.Incoming.Live {
		return nil, errPCIReservation
	}
	var target string
	switch r.Kind {
	case "vf", "gpu":
		if !pciAddress.MatchString(r.Device) {
			return nil, errPCIReservation
		}
		target = "host=" + r.Device
	case "vgpu":
		if !ValidID(r.Device) {
			return nil, errPCIReservation
		}
		target = "sysfsdev=/sys/bus/mdev/devices/" + r.Device
	default:
		return nil, errPCIReservation
	}
	return []string{"-device", "vfio-pci,id=bbh-assigned," + target}, nil
}

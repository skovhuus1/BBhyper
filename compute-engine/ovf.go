package compute

import (
	"bufio"
	"bytes"
	"crypto"
	_ "crypto/sha1"
	_ "crypto/sha256"
	_ "crypto/sha512"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxOVFDescriptor = 1 << 20
	maxOVFManifest   = 64 << 10
	maxOVFFiles      = 32
	ovfNamespace     = "http://schemas.dmtf.org/ovf/envelope/"
	bbhyperOVF       = "https://github.com/skovhuus1/BBhyper/ovf/1"
)

var errOVFLayout = errors.New("the OVF export must describe one VM with one standalone disk and supported network adapters")
var ovfDigestLine = regexp.MustCompile(`^(SHA1|SHA256|SHA512)\s*\((.+)\)\s*=\s*([[:xdigit:]]+)$`)

type ovfReference struct {
	ID          string `xml:"id,attr"`
	Href        string `xml:"href,attr"`
	Size        string `xml:"size,attr"`
	Compression string `xml:"compression,attr"`
	ChunkSize   string `xml:"chunkSize,attr"`
}

type ovfDisk struct {
	ID       string `xml:"diskId,attr"`
	File     string `xml:"fileRef,attr"`
	Capacity string `xml:"capacity,attr"`
	Units    string `xml:"capacityAllocationUnits,attr"`
	Parent   string `xml:"parentRef,attr"`
}

type ovfItem struct {
	Type          int      `xml:"ResourceType"`
	Quantity      string   `xml:"VirtualQuantity"`
	Units         string   `xml:"AllocationUnits"`
	Networks      []string `xml:"Connection"`
	NetworkModel  string   `xml:"ResourceSubType"`
	AdapterSlot   *uint8   `xml:"https://github.com/skovhuus1/BBhyper/ovf/1 slot,attr"`
	AdapterModel  string   `xml:"https://github.com/skovhuus1/BBhyper/ovf/1 model,attr"`
	HostResources []string `xml:"HostResource"`
}

type ovfConfig struct {
	Key   string `xml:"http://www.vmware.com/schema/ovf key,attr"`
	Value string `xml:"http://www.vmware.com/schema/ovf value,attr"`
}

type ovfHardware struct {
	Items        []ovfItem   `xml:"Item"`
	Ethernet     []ovfItem   `xml:"EthernetPortItem"`
	Storage      []ovfItem   `xml:"StorageItem"`
	VendorConfig []ovfConfig `xml:"http://www.vmware.com/schema/ovf Config"`
	BBHyper      *struct {
		DiskBus   string `xml:"diskBus,attr"`
		ModernCPU string `xml:"modernCPU,attr"`
	} `xml:"https://github.com/skovhuus1/BBhyper/ovf/1 Config"`
}

type ovfSystem struct {
	Name         string        `xml:"Name"`
	Hardware     []ovfHardware `xml:"VirtualHardwareSection"`
	VendorConfig []ovfConfig   `xml:"http://www.vmware.com/schema/ovf Config"`
}

type ovfEnvelope struct {
	XMLName     xml.Name       `xml:"Envelope"`
	Files       []ovfReference `xml:"References>File"`
	Disks       []ovfDisk      `xml:"DiskSection>Disk"`
	Systems     []ovfSystem    `xml:"VirtualSystem"`
	Collections []struct{}     `xml:"VirtualSystemCollection"`
	Options     []struct{}     `xml:"DeploymentOptionSection"`
}

type ovfPlan struct {
	Files      map[string]int64
	SystemDisk string
	Format     string
	Capacity   uint64
	Suggested  DiskImportSuggestion
}

func parseOVF(data []byte) (ovfPlan, error) {
	var envelope ovfEnvelope
	decoder := xml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&envelope); err != nil {
		return ovfPlan{}, fmt.Errorf("read OVF descriptor: %w", err)
	}
	if envelope.XMLName.Space != ovfNamespace+"1" && envelope.XMLName.Space != ovfNamespace+"2" {
		return ovfPlan{}, errors.New("unrecognized OVF envelope")
	}
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		switch value := token.(type) {
		case xml.CharData:
			if err == nil && len(bytes.TrimSpace(value)) == 0 {
				continue
			}
		case xml.Comment:
			if err == nil {
				continue
			}
		}
		return ovfPlan{}, errors.New("unexpected data after the OVF envelope")
	}
	if len(envelope.Systems) != 1 || len(envelope.Collections) != 0 || len(envelope.Options) != 0 ||
		len(envelope.Disks) != 1 || len(envelope.Files) == 0 || len(envelope.Files) > maxOVFFiles ||
		len(envelope.Systems[0].Hardware) != 1 {
		return ovfPlan{}, errOVFLayout
	}
	disk := envelope.Disks[0]
	if disk.ID == "" || disk.File == "" || disk.Parent != "" {
		return ovfPlan{}, errOVFLayout
	}
	capacity, err := ovfBytes(disk.Capacity, disk.Units)
	if err != nil || capacity == 0 || capacity%512 != 0 {
		return ovfPlan{}, errors.New("invalid OVF disk capacity")
	}
	plan := ovfPlan{Files: make(map[string]int64), Capacity: capacity}
	ids := make(map[string]bool)
	for _, file := range envelope.Files {
		name, err := ovfName(file.Href)
		if err != nil || file.ID == "" || ids[file.ID] || file.ChunkSize != "" ||
			(file.Compression != "" && file.Compression != "identity") {
			return ovfPlan{}, errors.New("unsupported OVF file reference")
		}
		if _, ok := plan.Files[name]; ok {
			return ovfPlan{}, errors.New("duplicate file reference in the OVF export")
		}
		ids[file.ID] = true
		size := int64(-1)
		if file.Size != "" {
			size, err = strconv.ParseInt(file.Size, 10, 64)
			if err != nil || size <= 0 {
				return ovfPlan{}, errors.New("invalid OVF file length")
			}
		}
		plan.Files[name] = size
		if file.ID == disk.File {
			plan.SystemDisk = name
			plan.Format = DiskImportSourceFormat(name)
			if _, err := diskImportDriver(plan.Format); err != nil {
				return ovfPlan{}, errOVFLayout
			}
		} else if !strings.EqualFold(path.Ext(name), ".nvram") {
			return ovfPlan{}, errOVFLayout
		}
	}
	if plan.SystemDisk == "" {
		return ovfPlan{}, errors.New("the OVF system disk reference is missing")
	}
	plan.Suggested, err = readOVFHardware(envelope.Systems[0], disk)
	if err != nil {
		return ovfPlan{}, err
	}
	return plan, nil
}

func readOVFHardware(system ovfSystem, disk ovfDisk) (DiskImportSuggestion, error) {
	hw := system.Hardware[0]
	items := append(append(hw.Items, hw.Ethernet...), hw.Storage...)
	result := DiskImportSuggestion{Name: strings.TrimSpace(system.Name)}
	if hw.BBHyper != nil {
		result.DiskBus = hw.BBHyper.DiskBus
		switch hw.BBHyper.ModernCPU {
		case "true":
			result.ModernCPU = true
		case "", "false":
		default:
			return DiskImportSuggestion{}, errors.New("invalid OVF modern CPU setting")
		}
	}
	var diskDrives, networkAdapters int
	var extraAdapters []OVFNetworkAdapter
	var primarySeen, explicitSlots bool
	for _, item := range items {
		switch item.Type {
		case 3:
			count, err := strconv.ParseUint(strings.TrimSpace(item.Quantity), 10, 32)
			if err != nil || count == 0 || result.VCPUs != 0 {
				return DiskImportSuggestion{}, errOVFLayout
			}
			result.VCPUs = uint(count)
		case 4:
			memory, err := ovfBytes(item.Quantity, item.Units)
			if err != nil || memory == 0 || result.MemoryMiB != 0 {
				return DiskImportSuggestion{}, errOVFLayout
			}
			result.MemoryMiB = (memory-1)>>20 + 1
		case 10:
			networkAdapters++
			if networkAdapters > maxOVFNetworkAdapters || len(item.Networks) > 1 {
				return DiskImportSuggestion{}, errOVFLayout
			}
			if networkAdapters == 1 {
				explicitSlots = item.AdapterSlot != nil
			}
			if explicitSlots != (item.AdapterSlot != nil) || !explicitSlots && item.AdapterModel != "" {
				return DiskImportSuggestion{}, errOVFLayout
			}
			slot := uint8(networkAdapters - 1)
			if explicitSlots {
				slot = *item.AdapterSlot
			}
			var source string
			if len(item.Networks) == 1 {
				source = strings.TrimSpace(item.Networks[0])
			}
			model := OVFNetworkAdapter{Slot: slot, SourceNetwork: source, Model: ovfNICModel(item.NetworkModel)}
			if explicitSlots {
				model.Model = VMNICModel(item.AdapterModel)
			}
			if !model.Model.Valid() {
				return DiskImportSuggestion{}, errOVFLayout
			}
			if slot == 0 {
				if primarySeen {
					return DiskImportSuggestion{}, errOVFLayout
				}
				result.SourceNetwork = source
				if explicitSlots {
					result.PrimaryNICModel = model.Model
				}
				primarySeen = true
			} else {
				extraAdapters = append(extraAdapters, model)
			}
		case 17:
			diskDrives++
			if diskDrives > 1 || len(item.HostResources) != 1 ||
				strings.TrimSpace(item.HostResources[0]) != "ovf:/disk/"+disk.ID {
				return DiskImportSuggestion{}, errOVFLayout
			}
		}
	}
	configuration, err := newOVFNetworkAdapters(extraAdapters)
	if err != nil {
		return DiskImportSuggestion{}, err
	}
	result.AdditionalNetworkAdapters = configuration
	for _, cfg := range append(system.VendorConfig, hw.VendorConfig...) {
		value := strings.ToLower(strings.TrimSpace(cfg.Value))
		switch strings.ToLower(cfg.Key) {
		case "firmware":
			if value == "efi" {
				value = FirmwareUEFI
			}
			if (value != FirmwareUEFI && value != FirmwareBIOS) ||
				(result.GuestFirmware.Mode != "" && result.GuestFirmware.Mode != value) {
				return DiskImportSuggestion{}, errors.New("unsupported or conflicting OVF firmware")
			}
			result.GuestFirmware.Mode = value
		case "uefi.secureboot.enabled":
			if value != "true" && value != "false" {
				return DiskImportSuggestion{}, errors.New("invalid OVF Secure Boot setting")
			}
			result.GuestFirmware.SecureBoot = value == "true"
		}
	}
	if result.GuestFirmware.SecureBoot && result.GuestFirmware.Mode == "" {
		result.GuestFirmware.Mode = FirmwareUEFI
	}
	if !result.valid() {
		return DiskImportSuggestion{}, errors.New("invalid OVF guest settings")
	}
	return result, nil
}

func ovfNICModel(subtype string) VMNICModel {
	switch strings.ToLower(strings.TrimSpace(subtype)) {
	case "e1000":
		return NICE1000
	case "e1000e":
		return NICE1000E
	case "rtl8139":
		return NICRTL8139
	}
	return ""
}

func ovfBytes(quantity, units string) (uint64, error) {
	value, err := strconv.ParseUint(strings.TrimSpace(quantity), 10, 63)
	if err != nil {
		return 0, err
	}
	unit := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(units)), " ", "")
	switch unit {
	case "", "byte", "bytes":
		return value, nil
	case "megabytes", "megabyte", "mib":
		unit = "byte*2^20"
	}
	base, power, ok := strings.Cut(unit, "^")
	exponent, err := strconv.ParseUint(power, 10, 8)
	if !ok || (base != "byte*2" && base != "byte*10") || err != nil {
		return 0, errors.New("unsupported OVF allocation units")
	}
	multiplier := uint64(2)
	if base == "byte*10" {
		multiplier = 10
	}
	for n := uint64(0); n < exponent; n++ {
		if value > math.MaxInt64/multiplier {
			return 0, errors.New("OVF allocation overflows")
		}
		value *= multiplier
	}
	return value, nil
}

func ovfName(href string) (string, error) {
	name, err := url.PathUnescape(href)
	if err != nil || !validISOComponent(name) || strings.ContainsAny(name, ":?#") || strings.TrimSpace(name) != name {
		return "", errors.New("OVF references must name a local sibling file")
	}
	return name, nil
}

type ovfDigest struct {
	Hash crypto.Hash
	Sum  []byte
}

func parseOVFManifest(data []byte, descriptor string, references map[string]int64) (map[string]ovfDigest, error) {
	digests := make(map[string]ovfDigest)
	reader := bufio.NewScanner(bytes.NewReader(data))
	for reader.Scan() {
		line := strings.TrimSpace(reader.Text())
		if line == "" {
			continue
		}
		match := ovfDigestLine.FindStringSubmatch(line)
		if match == nil {
			return nil, errors.New("invalid OVF manifest line")
		}
		name, err := ovfName(match[2])
		if err != nil {
			return nil, err
		}
		if _, ok := references[name]; !ok && name != descriptor {
			return nil, errors.New("the manifest names a file outside the OVF descriptor")
		}
		if _, ok := digests[name]; ok {
			return nil, errors.New("duplicate checksum in OVF manifest")
		}
		hash := crypto.SHA256
		switch match[1] {
		case "SHA1":
			hash = crypto.SHA1
		case "SHA512":
			hash = crypto.SHA512
		}
		sum, err := hex.DecodeString(match[3])
		if err != nil || len(sum) != hash.Size() {
			return nil, errors.New("invalid digest size in OVF manifest")
		}
		digests[name] = ovfDigest{Hash: hash, Sum: sum}
	}
	if err := reader.Err(); err != nil {
		return nil, err
	}
	for name := range references {
		if _, ok := digests[name]; !ok {
			return nil, errors.New("a package file is missing its manifest checksum")
		}
	}
	return digests, nil
}

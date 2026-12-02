package compute

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

type xvaValue struct {
	Raw     string     `xml:",chardata"`
	String  *string    `xml:"string"`
	Int     *string    `xml:"int"`
	I4      *string    `xml:"i4"`
	I8      *string    `xml:"i8"`
	Boolean *string    `xml:"boolean"`
	Struct  *xvaStruct `xml:"struct"`
	Array   []xvaValue `xml:"array>data>value"`
}

func (value xvaValue) text() string {
	for _, field := range []*string{value.String, value.Int, value.I4, value.I8, value.Boolean} {
		if field != nil {
			return strings.TrimSpace(*field)
		}
	}
	return strings.TrimSpace(value.Raw)
}

func (value xvaValue) number() uint64 {
	number, _ := strconv.ParseUint(value.text(), 10, 64)
	return number
}

func (value xvaValue) enabled() bool {
	text := value.text()
	return text == "1" || strings.EqualFold(text, "true")
}

type xvaStruct struct {
	Members []struct {
		Name  string   `xml:"name"`
		Value xvaValue `xml:"value"`
	} `xml:"member"`
}

func (record *xvaStruct) fields() (map[string]xvaValue, error) {
	if record == nil {
		return nil, errors.New("XVA record is missing")
	}
	fields := make(map[string]xvaValue, len(record.Members))
	for _, member := range record.Members {
		if _, exists := fields[member.Name]; exists || member.Name == "" {
			return nil, errors.New("XVA record has an invalid or repeated field")
		}
		fields[member.Name] = member.Value
	}
	return fields, nil
}

type xvaObject struct {
	class  string
	fields map[string]xvaValue
}

type xvaPlan struct {
	disk      string
	capacity  uint64
	suggested DiskImportSuggestion
}

func readXVAMetadata(data []byte) (xvaPlan, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var document struct {
		XMLName xml.Name   `xml:"value"`
		Header  *xvaStruct `xml:"struct"`
	}
	if err := decoder.Decode(&document); err != nil {
		return xvaPlan{}, err
	}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return xvaPlan{}, err
		}
		switch token := token.(type) {
		case xml.Comment:
			continue
		case xml.CharData:
			if len(bytes.TrimSpace(token)) == 0 {
				continue
			}
		}
		return xvaPlan{}, errors.New("unexpected data after XVA metadata")
	}
	header, err := document.Header.fields()
	if err != nil {
		return xvaPlan{}, err
	}
	version, err := header["version"].Struct.fields()
	if err != nil || version["export_vsn"].number() != 2 {
		return xvaPlan{}, errors.New("XVA must use inline checksums and export version 2")
	}
	objects := make(map[string]xvaObject, len(header["objects"].Array))
	var vmID string
	for _, object := range header["objects"].Array {
		record, err := object.Struct.fields()
		if err != nil {
			return xvaPlan{}, err
		}
		id, class := record["id"].text(), strings.ToUpper(record["class"].text())
		if _, exists := objects[id]; exists || !validXVAReference(id) || class == "" {
			return xvaPlan{}, errors.New("invalid or duplicate XVA object reference")
		}
		fields, err := record["snapshot"].Struct.fields()
		if err != nil {
			return xvaPlan{}, err
		}
		if class == "VM" {
			if vmID != "" {
				return xvaPlan{}, errors.New("XVA must contain exactly one VM")
			}
			vmID = id
		}
		if class == "VTPM" || class == "VGPU" {
			return xvaPlan{}, errors.New("XVA has a virtual TPM or GPU")
		}
		objects[id] = xvaObject{class: class, fields: fields}
	}
	if vmID == "" {
		return xvaPlan{}, errors.New("XVA must contain exactly one VM")
	}
	suggested, err := xvaVMSettings(objects[vmID].fields)
	if err != nil {
		return xvaPlan{}, err
	}
	var disk, vif string
	for _, object := range objects {
		switch object.class {
		case "VBD":
			if object.fields["type"].text() == "CD" {
				continue
			}
			ref := object.fields["VDI"].text()
			if disk != "" || object.fields["VM"].text() != vmID || object.fields["type"].text() != "Disk" ||
				object.fields["empty"].enabled() || objects[ref].class != "VDI" {
				return xvaPlan{}, errors.New("XVA requires one attached system disk")
			}
			disk = ref
		case "VIF":
			ref := object.fields["network"].text()
			if vif != "" || object.fields["VM"].text() != vmID || objects[ref].class != "NETWORK" {
				return xvaPlan{}, errors.New("XVA supports at most one network interface")
			}
			vif = ref
			suggested.SourceNetwork = objects[ref].fields["name_label"].text()
		}
	}
	capacity := objects[disk].fields["virtual_size"].number()
	if !(ImportedDisk{VirtualBytes: capacity}).validBytes() || !suggested.valid() {
		return xvaPlan{}, errors.New("XVA has invalid capacity or VM settings")
	}
	return xvaPlan{disk: disk, capacity: capacity, suggested: suggested}, nil
}

func xvaVMSettings(fields map[string]xvaValue) (DiskImportSuggestion, error) {
	domain := strings.ToLower(fields["domain_type"].text())
	if (domain != "" && domain != "hvm" && domain != "unspecified") ||
		(domain != "hvm" && fields["HVM_boot_policy"].text() == "") ||
		fields["is_a_snapshot"].enabled() || fields["is_a_template"].enabled() ||
		fields["is_control_domain"].enabled() || strings.EqualFold(fields["power_state"].text(), "suspended") ||
		len(fields["VTPMs"].Array) != 0 || len(fields["VGPUs"].Array) != 0 {
		return DiskImportSuggestion{}, errors.New("XVA requires an HVM guest without snapshot, suspend, TPM or GPU state")
	}
	vcpus := fields["VCPUs_at_startup"].number()
	memory := fields["memory_dynamic_max"].number()
	if memory == 0 {
		memory = fields["memory_static_max"].number()
	}
	if vcpus == 0 || vcpus > math.MaxUint32 || memory == 0 || memory > math.MaxInt64 {
		return DiskImportSuggestion{}, errors.New("XVA has invalid CPU or RAM values")
	}
	var firmware GuestFirmware
	if fields["HVM_boot_params"].Struct != nil {
		params, err := fields["HVM_boot_params"].Struct.fields()
		if err != nil {
			return DiskImportSuggestion{}, err
		}
		switch mode := strings.ToLower(params["firmware"].text()); mode {
		case "", FirmwareBIOS:
		case FirmwareUEFI:
			firmware.Mode = FirmwareUEFI
		default:
			return DiskImportSuggestion{}, fmt.Errorf("unsupported XVA firmware %q", mode)
		}
	}
	if firmware.Mode == FirmwareUEFI && fields["platform"].Struct != nil {
		platform, err := fields["platform"].Struct.fields()
		if err != nil {
			return DiskImportSuggestion{}, err
		}
		firmware.SecureBoot = platform["secureboot"].enabled()
	}
	return DiskImportSuggestion{Name: fields["name_label"].text(), VCPUs: uint(vcpus), MemoryMiB: (memory-1)>>20 + 1,
		GuestFirmware: firmware, DiskBus: DiskBusSATA, Manifest: true}, nil
}

func validXVAReference(ref string) bool {
	suffix, found := strings.CutPrefix(ref, "Ref:")
	number, err := strconv.ParseUint(suffix, 10, 31)
	return found && err == nil && strconv.FormatUint(number, 10) == suffix
}

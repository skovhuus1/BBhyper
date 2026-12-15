package compute

import (
	"bytes"
	"encoding/xml"
	"text/template"
)

const (
	ovaDiskName = "system.vmdk"
	ovaOVFName  = "machine.ovf"
	ovaMFName   = "machine.mf"
)

var ovaDescriptor = template.Must(template.New("ovf").Funcs(template.FuncMap{
	"xml": func(s string) string {
		var escaped bytes.Buffer
		_ = xml.EscapeText(&escaped, []byte(s))
		return escaped.String()
	},
}).Parse(xml.Header + `<Envelope xmlns="http://schemas.dmtf.org/ovf/envelope/1"
  xmlns:ovf="http://schemas.dmtf.org/ovf/envelope/1"
  xmlns:rasd="http://schemas.dmtf.org/wbem/wscim/1/cim-schema/2/CIM_ResourceAllocationSettingData"
  xmlns:vssd="http://schemas.dmtf.org/wbem/wscim/1/cim-schema/2/CIM_VirtualSystemSettingData"
  xmlns:vmw="http://www.vmware.com/schema/ovf"
  xmlns:bbh="` + bbhyperOVF + `">
  <References>
    <File ovf:id="system-file" ovf:href="` + ovaDiskName + `" ovf:size="{{.DiskSize}}"/>
    {{range .Extra}}<File ovf:id="{{.ID}}-file" ovf:href="{{.ID}}.vmdk" ovf:size="{{.Size}}"/>
    {{end}}</References>
  <DiskSection>
    <Info>System disk</Info>
    <Disk ovf:diskId="system" ovf:fileRef="system-file" ovf:capacity="{{.Capacity}}"
      ovf:format="http://www.vmware.com/interfaces/specifications/vmdk.html#streamOptimized"/>
    {{range .Extra}}<Disk ovf:diskId="{{.ID}}" ovf:fileRef="{{.ID}}-file" ovf:capacity="{{.Capacity}}"
      ovf:format="http://www.vmware.com/interfaces/specifications/vmdk.html#streamOptimized"/>
    {{end}}</DiskSection>{{if .Networks}}
  <NetworkSection>
    <Info>Source networks</Info>{{range .Networks}}
    <Network ovf:name="{{xml .}}"><Description>Choose a destination network during import.</Description></Network>{{end}}
  </NetworkSection>{{end}}
  <VirtualSystem ovf:id="{{.ID}}">
    <Info>BBHyper virtual machine</Info>
    <Name>{{xml .Name}}</Name>
    <VirtualHardwareSection>
      <Info>Virtual hardware</Info>
      <System>
        <vssd:ElementName>Virtual hardware</vssd:ElementName>
        <vssd:InstanceID>0</vssd:InstanceID>
        <vssd:VirtualSystemIdentifier>{{.ID}}</vssd:VirtualSystemIdentifier>
        <vssd:VirtualSystemType>vmx-13</vssd:VirtualSystemType>
      </System>
      <Item>
        <rasd:AllocationUnits>hertz * 10^6</rasd:AllocationUnits>
        <rasd:ElementName>Processor</rasd:ElementName>
        <rasd:InstanceID>1</rasd:InstanceID>
        <rasd:ResourceType>3</rasd:ResourceType>
        <rasd:VirtualQuantity>{{.VCPUs}}</rasd:VirtualQuantity>
      </Item>
      <Item>
        <rasd:AllocationUnits>byte * 2^20</rasd:AllocationUnits>
        <rasd:ElementName>Memory</rasd:ElementName>
        <rasd:InstanceID>2</rasd:InstanceID>
        <rasd:ResourceType>4</rasd:ResourceType>
        <rasd:VirtualQuantity>{{.MemoryMiB}}</rasd:VirtualQuantity>
      </Item>
      <Item>
        <rasd:Address>0</rasd:Address>
        <rasd:ElementName>SATA controller</rasd:ElementName>
        <rasd:InstanceID>3</rasd:InstanceID>
        <rasd:ResourceSubType>vmware.sata.ahci</rasd:ResourceSubType>
        <rasd:ResourceType>20</rasd:ResourceType>
      </Item>
      <Item>
        <rasd:AddressOnParent>0</rasd:AddressOnParent>
        <rasd:ElementName>System disk</rasd:ElementName>
        <rasd:HostResource>ovf:/disk/system</rasd:HostResource>
        <rasd:InstanceID>4</rasd:InstanceID>
        <rasd:Parent>3</rasd:Parent>
        <rasd:ResourceType>17</rasd:ResourceType>
      </Item>{{range .Extra}}
      <Item>
        <rasd:AddressOnParent>{{.Slot}}</rasd:AddressOnParent>
        <rasd:ElementName>Data disk {{.Slot}}</rasd:ElementName>
        <rasd:HostResource>ovf:/disk/{{.ID}}</rasd:HostResource>
        <rasd:InstanceID>{{.Instance}}</rasd:InstanceID>
        <rasd:Parent>3</rasd:Parent>
        <rasd:ResourceType>17</rasd:ResourceType>
      </Item>{{end}}{{range .Adapters}}
      <Item bbh:slot="{{.Slot}}" bbh:model="{{.Model}}">
        <rasd:AutomaticAllocation>false</rasd:AutomaticAllocation>
        {{if .SourceNetwork}}<rasd:Connection>{{xml .SourceNetwork}}</rasd:Connection>{{end}}
        <rasd:ElementName>Network adapter {{.Slot}}</rasd:ElementName>
        <rasd:InstanceID>{{.InstanceID}}</rasd:InstanceID>
        <rasd:ResourceSubType>{{.ResourceSubType}}</rasd:ResourceSubType>
        <rasd:ResourceType>10</rasd:ResourceType>
      </Item>{{end}}
      <vmw:Config ovf:required="false" vmw:key="firmware" vmw:value="{{.Firmware}}"/>
      <vmw:Config ovf:required="false" vmw:key="uefi.secureBoot.enabled" vmw:value="{{.GuestFirmware.SecureBoot}}"/>
      <bbh:Config ovf:required="false" diskBus="{{.Controller}}"{{if .ModernCPU}} modernCPU="true"{{end}}/>
    </VirtualHardwareSection>
  </VirtualSystem>
</Envelope>
`))

type ovaExtraDisk struct {
	ID             string
	Size           int64
	Capacity       uint64
	Slot, Instance uint8
}

func encodeExportOVF(vm Definition, size int64, capacity uint64, adapters []OVFNetworkAdapter, extra ...ovaExtraDisk) ([]byte, error) {
	firmware := FirmwareBIOS
	if vm.GuestFirmware.Mode == FirmwareUEFI {
		firmware = "efi"
	}
	controller := vm.DiskBus
	if controller == "" {
		controller = DiskBusVirtIO
	}
	type descriptorAdapter struct {
		OVFNetworkAdapter
		InstanceID      uint8
		ResourceSubType string
	}
	var networks []string
	seen := make(map[string]bool)
	items := make([]descriptorAdapter, 0, len(adapters))
	for _, adapter := range adapters {
		if name := adapter.SourceNetwork; name != "" && !seen[name] {
			seen[name] = true
			networks = append(networks, name)
		}
		subtype := "E1000"
		switch adapter.Model {
		case NICE1000E:
			subtype = "E1000E"
		case NICRTL8139:
			subtype = "RTL8139"
		}
		items = append(items, descriptorAdapter{adapter, 5 + adapter.Slot, subtype})
	}
	var result bytes.Buffer
	err := ovaDescriptor.Execute(&result, struct {
		Definition
		DiskSize             int64
		Capacity             uint64
		Networks             []string
		Adapters             []descriptorAdapter
		Firmware, Controller string
		Extra                []ovaExtraDisk
	}{vm, size, capacity, networks, items, firmware, controller, extra})
	return result.Bytes(), err
}

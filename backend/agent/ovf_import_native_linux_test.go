package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtualization-platform/compute-engine"
)

func TestNativeOVFImport(t *testing.T) {
	client, agentID := nativeImportClient(t)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	stem := compute.NewID() + " export"
	nameOVF, nameMF, nameVMDK := stem+".ovf", stem+".mf", stem+" disk.vmdk"
	raw := filepath.Join(t.TempDir(), "boot.raw")
	const capacity = 12 << 20
	contents := make([]byte, capacity)
	copy(contents[512:], "verified import sector")
	if err := os.WriteFile(raw, contents, 0600); err != nil {
		t.Fatal(err)
	}
	diskPath := filepath.Join(compute.DiskImportInbox, nameVMDK)
	if output, err := exec.CommandContext(ctx, "/usr/bin/qemu-img", "convert", "-f", "raw", "-O", "vmdk",
		"-o", "subformat=streamOptimized", raw, diskPath).CombinedOutput(); err != nil {
		t.Fatalf("create VMDK: %v: %s", err, output)
	}
	t.Cleanup(func() { _ = os.Remove(diskPath) })
	disk, err := os.ReadFile(diskPath)
	if err != nil {
		t.Fatal(err)
	}
	descriptor := []byte(fmt.Sprintf(`<?xml version="1.0"?>
<Envelope xmlns="http://schemas.dmtf.org/ovf/envelope/1"
  xmlns:ovf="http://schemas.dmtf.org/ovf/envelope/1"
  xmlns:rasd="http://schemas.dmtf.org/wbem/wscim/1/cim-schema/2/CIM_ResourceAllocationSettingData"
  xmlns:vmw="http://www.vmware.com/schema/ovf">
  <References><File ovf:id="file1" ovf:href="%s" ovf:size="%d"/></References>
  <DiskSection><Info>Disks</Info><Disk ovf:diskId="disk1" ovf:fileRef="file1" ovf:capacity="12" ovf:capacityAllocationUnits="byte * 2^20"/></DiskSection>
  <NetworkSection><Info>Networks</Info><Network ovf:name="Export network"/></NetworkSection>
  <VirtualSystem ovf:id="test">
    <Info>Single guest</Info><Name>Billing appliance</Name>
    <VirtualHardwareSection>
      <Info>Virtual hardware</Info>
      <Item><rasd:ResourceType>3</rasd:ResourceType><rasd:VirtualQuantity>2</rasd:VirtualQuantity></Item>
      <Item><rasd:ResourceType>4</rasd:ResourceType><rasd:AllocationUnits>byte * 2^20</rasd:AllocationUnits><rasd:VirtualQuantity>3072</rasd:VirtualQuantity></Item>
      <Item><rasd:ResourceType>10</rasd:ResourceType><rasd:Connection>Export network</rasd:Connection></Item>
      <Item><rasd:ResourceType>17</rasd:ResourceType><rasd:HostResource>ovf:/disk/disk1</rasd:HostResource></Item>
      <vmw:Config ovf:required="false" vmw:key="firmware" vmw:value="efi"/>
      <vmw:Config ovf:required="false" vmw:key="uefi.secureBoot.enabled" vmw:value="true"/>
    </VirtualHardwareSection>
  </VirtualSystem>
</Envelope>`, url.PathEscape(nameVMDK), len(disk)))
	manifest := func(diskSum string) []byte {
		return []byte(fmt.Sprintf("SHA256(%s)= %x\nSHA256(%s)= %s\n", nameOVF, sha256.Sum256(descriptor), nameVMDK, diskSum))
	}
	correct := manifest(fmt.Sprintf("%x", sha256.Sum256(disk)))
	put := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(compute.DiskImportInbox, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(path) })
		return path
	}
	ovfPath, mfPath := put(nameOVF, descriptor), put(nameMF, correct)
	expected := compute.DiskImportSuggestion{Name: "Billing appliance", VCPUs: 2, MemoryMiB: 3072,
		GuestFirmware: compute.GuestFirmware{Mode: compute.FirmwareUEFI, SecureBoot: true},
		SourceNetwork: "Export network", Manifest: true}
	preview := func(name string) compute.DiskImportSource {
		t.Helper()
		source, err := client.PreviewDiskImport(ctx, agentID, DiskImportQuery{Name: name})
		if err != nil || source.VirtualBytes != capacity || source.Suggested != expected {
			t.Fatalf("preview %s: %+v, %v", name, source, err)
		}
		return source
	}
	importSource := func(source compute.DiskImportSource, failure string) {
		t.Helper()
		id := compute.NewID()
		spec := compute.VMImportSpec{Name: "Test import", VCPUs: 1, MemoryMiB: 384, DiskBus: compute.DiskBusSATA, Source: source}
		status := finishNativeImport(t, ctx, client, agentID, id, spec)
		if failure != "" {
			if status.State != "failed" || status.ErrorCode != failure {
				t.Fatalf("import should fail with %s: %+v", failure, status)
			}
			if _, err := compute.Load(compute.DefinitionsDir, id); !os.IsNotExist(err) {
				t.Fatal("a rejected package published a VM")
			}
			return
		}
		guest, err := compute.Load(compute.DefinitionsDir, id)
		if status.State != "completed" || status.VirtualBytes != capacity || err != nil ||
			guest.ImportedDisk.SourceFormat != "vmdk" || guest.ImportedDisk.PackageFormat != compute.DiskImportSourceFormat(source.Name) {
			t.Fatalf("package import: %+v, %+v, %v", status, guest, err)
		}
		target := filepath.Join("/var/lib/private", "bbhyper-guest-"+id, "disk.qcow2")
		if output, err := exec.CommandContext(ctx, "/usr/bin/qemu-img", "compare", "-f", "raw", "-F", "qcow2", raw, target).CombinedOutput(); err != nil {
			t.Fatalf("imported disk differs from source: %v: %s", err, output)
		}
	}
	approved := preview(nameOVF)
	importSource(approved, "")
	changed := time.Now().Add(2 * time.Minute)
	if err := os.Chtimes(diskPath, changed, changed); err != nil {
		t.Fatal(err)
	}
	importSource(approved, "vm_import_changed")
	for _, path := range []string{ovfPath, mfPath, diskPath} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	for _, variant := range []struct {
		name     string
		manifest []byte
		failure  string
	}{
		{stem + ".ova", correct, ""},
		{stem + " mismatch.ova", manifest(strings.Repeat("0", 64)), "vm_import_checksum"},
	} {
		var packed bytes.Buffer
		writer := tar.NewWriter(&packed)
		for _, member := range []struct {
			name string
			data []byte
		}{{nameOVF, descriptor}, {nameMF, variant.manifest}, {nameVMDK, disk}} {
			if err := writer.WriteHeader(&tar.Header{Name: member.name, Mode: 0600, Size: int64(len(member.data)), Format: tar.FormatUSTAR}); err != nil {
				t.Fatal(err)
			}
			if _, err := writer.Write(member.data); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		path := put(variant.name, packed.Bytes())
		importSource(preview(variant.name), variant.failure)
		actual, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(actual, packed.Bytes()) {
			t.Fatalf("source archive changed: %v", err)
		}
	}
}

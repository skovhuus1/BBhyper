package compute

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/cespare/xxhash/v2"
	"github.com/klauspost/compress/zstd"
)

func TestXVAArchive(t *testing.T) {
	raw := make([]byte, 3*xvaChunkSize+512)
	copy(raw, "boot block")
	copy(raw[2*xvaChunkSize:], "nonzero data after a hole")
	copy(raw[3*xvaChunkSize:], "short final block")
	metadata := xvaTestMetadata(len(raw), "uefi")
	for _, extension := range []string{"xva", "xva.gz", "xva.zst"} {
		t.Run(extension, func(t *testing.T) {
			archive := xvaTestArchive(t, metadata, raw, extension, false)
			imported, err := openXVAArchive(t.Context(), bytes.NewReader(archive))
			if err != nil {
				t.Fatal(err)
			}
			defer imported.close()
			want := DiskImportSuggestion{Name: "Migration test & guest", VCPUs: 1, MemoryMiB: 384,
				GuestFirmware: GuestFirmware{Mode: FirmwareUEFI, SecureBoot: true},
				SourceNetwork: "Source LAN", DiskBus: DiskBusSATA, Manifest: true}
			if imported.plan.capacity != uint64(len(raw)) || imported.plan.suggested != want {
				t.Fatalf("unexpected import plan: %+v", imported.plan)
			}
			reconstructed := make(xvaMemoryDisk, len(raw))
			if err := imported.extract(t.Context(), reconstructed); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(reconstructed, raw) {
				t.Fatal("assembled XVA disk differs from the original bytes")
			}
		})
	}
	archive := xvaTestArchive(t, metadata, raw, "xva", true)
	imported, err := openXVAArchive(t.Context(), bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	defer imported.close()
	if err := imported.extract(t.Context(), make(xvaMemoryDisk, len(raw))); !errors.Is(err, ErrImportChecksum) {
		t.Fatalf("data with a wrong checksum was accepted: %v", err)
	}
	for _, data := range []string{
		strings.Replace(metadata, "<value>hvm</value>", "<value>pv</value>", 1),
		strings.Replace(metadata, "<value>Ref:2</value>", "<value>Ref:100</value>", 1),
		metadata + "<value/>",
	} {
		if _, err := readXVAMetadata([]byte(data)); err == nil {
			t.Fatal("malformed or unsupported XVA metadata was accepted")
		}
	}
}

type xvaMemoryDisk []byte

func (disk xvaMemoryDisk) WriteAt(data []byte, offset int64) (int, error) {
	size := copy(disk[offset:], data)
	if size != len(data) {
		return size, io.ErrShortWrite
	}
	return size, nil
}

func xvaTestMetadata(capacity int, firmware string) string {
	member := func(name, value string) string {
		return "<member><name>" + name + "</name><value>" + value + "</value></member>"
	}
	record := func(fields ...string) string {
		return "<struct>" + strings.Join(fields, "") + "</struct>"
	}
	object := func(class, id string, fields ...string) string {
		return "<value>" + record(member("class", class), member("id", id), member("snapshot", record(fields...))) + "</value>"
	}
	return "<value>" + record(
		member("version", record(member("export_vsn", "<i4>2</i4>"))),
		member("objects", "<array><data>"+
			object("VM", "Ref:1", member("name_label", "Migration test &amp; guest"), member("VCPUs_at_startup", "1"),
				member("memory_dynamic_max", "<i8>402653184</i8>"), member("domain_type", "hvm"), member("power_state", "Halted"),
				member("HVM_boot_policy", "BIOS order"), member("HVM_boot_params", record(member("firmware", firmware))),
				member("platform", record(member("secureboot", "true"))))+
			object("VBD", "Ref:3", member("VM", "Ref:1"), member("VDI", "Ref:2"), member("type", "Disk"),
				member("empty", "<boolean>0</boolean>"))+
			object("VDI", "Ref:2", member("virtual_size", fmt.Sprint(capacity)))+
			object("network", "Ref:4", member("name_label", "Source LAN"))+
			object("VIF", "Ref:5", member("VM", "Ref:1"), member("network", "Ref:4"))+
			"</data></array>")) + "</value>"
}

func xvaTestArchive(t *testing.T, metadata string, raw []byte, format string, badChecksum bool) []byte {
	t.Helper()
	var data bytes.Buffer
	var writer io.Writer = &data
	var compressor io.Closer
	switch format {
	case "xva.gz":
		gzip := gzip.NewWriter(writer)
		writer, compressor = gzip, gzip
	case "xva.zst":
		zstd, err := zstd.NewWriter(writer, zstd.WithEncoderConcurrency(1))
		if err != nil {
			t.Fatal(err)
		}
		writer, compressor = zstd, zstd
	}
	archive := tar.NewWriter(writer)
	write := func(name string, data []byte) {
		t.Helper()
		if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(data)), Format: tar.FormatUSTAR}); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	write("ova.xml", []byte(metadata))
	for _, block := range []struct {
		number int
		data   []byte
	}{
		{0, raw[:xvaChunkSize]},
		{1, nil}, // XAPI keepalive. The next logical chunk is also omitted because it consists of zeros.
		{3, raw[2*xvaChunkSize : 3*xvaChunkSize]},
		{4, raw[3*xvaChunkSize:]},
	} {
		name := fmt.Sprintf("Ref:2/%08d", block.number)
		write(name, block.data)
		if block.number == 0 {
			write(name+".checksum", fmt.Appendf(nil, "%x", sha1.Sum(block.data)))
		} else if badChecksum && block.number == 3 {
			write(name+".xxhash", []byte("0000000000000000"))
		} else {
			write(name+".xxhash", fmt.Appendf(nil, "%016X", xxhash.Sum64(block.data)))
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if compressor != nil {
		if err := compressor.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return data.Bytes()
}

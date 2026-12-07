package compute

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"testing"
)

const recoveryTestEFIType = "c12a7328-f81f-11d2-ba4b-00a0c93ec93b"

func recoveryTestGPT(sectorBytes, capacity int) []byte {
	disk := make([]byte, capacity)
	lastLBA := capacity/sectorBytes - 1
	entryArray := make([]byte, 128*128)
	arrayBlocks := len(entryArray) / sectorBytes
	first, last := 2+arrayBlocks, lastLBA-arrayBlocks-1
	copy(entryArray, []byte{0x28, 0x73, 0x2a, 0xc1, 0x1f, 0xf8, 0xd2, 0x11, 0xba, 0x4b, 0, 0xa0, 0xc9, 0x3e, 0xc9, 0x3b})
	entryArray[16] = 9
	le := binary.LittleEndian
	le.PutUint64(entryArray[32:40], uint64(first))
	le.PutUint64(entryArray[40:48], uint64(first+7))
	for i, r := range "EFI" {
		le.PutUint16(entryArray[56+i*2:], uint16(r))
	}
	for _, layout := range [][3]int{{1, lastLBA, 2}, {lastLBA, 1, lastLBA - arrayBlocks}} {
		current, alternate, entries := layout[0], layout[1], layout[2]
		header := disk[current*sectorBytes : (current+1)*sectorBytes]
		copy(header, "EFI PART")
		le.PutUint32(header[8:12], 0x10000)
		le.PutUint32(header[12:16], 92)
		le.PutUint64(header[24:32], uint64(current))
		le.PutUint64(header[32:40], uint64(alternate))
		le.PutUint64(header[40:48], uint64(first))
		le.PutUint64(header[48:56], uint64(last))
		header[56] = 7
		le.PutUint64(header[72:80], uint64(entries))
		le.PutUint32(header[80:84], 128)
		le.PutUint32(header[84:88], 128)
		le.PutUint32(header[88:92], crc32.ChecksumIEEE(entryArray))
		le.PutUint32(header[16:20], crc32.ChecksumIEEE(header[:92]))
		copy(disk[entries*sectorBytes:], entryArray)
	}
	disk[510], disk[511] = 0x55, 0xaa
	putRecoveryMBREntry(disk, 0, 0xee, 1, uint32(lastLBA))
	return disk
}

func TestRecoveryGPT(t *testing.T) {
	for _, sectorBytes := range []int{512, 4096} {
		disk := recoveryTestGPT(sectorBytes, 1<<20)
		read := func() RecoveryPartitionTable {
			t.Helper()
			report := inspectRecoveryPartitions(bytes.NewReader(disk), uint64(len(disk)))
			if !report.valid(uint64(len(disk))) {
				t.Fatalf("invalid recovery partition report: %+v", report)
			}
			return report
		}
		report := read()
		if report.Scheme != "gpt" || report.State != "readable" || report.SectorBytes != uint64(sectorBytes) ||
			len(report.Partitions) != 1 || report.Partitions[0].Type != recoveryTestEFIType ||
			report.Partitions[0].Name != "EFI" || report.Partitions[0].Sectors != 8 {
			t.Fatalf("wrong GPT report for %d byte sectors: %+v", sectorBytes, report)
		}
		disk[2*sectorBytes+56] ^= 1
		if report := read(); report.State != "backup-only" || len(report.Partitions) != 1 {
			t.Fatalf("failed to find the valid backup after a primary entry CRC error: %+v", report)
		}
		disk[len(disk)-sectorBytes+16] ^= 1
		if report := read(); report.State != "damaged" || len(report.Partitions) != 0 {
			t.Fatalf("corrupt GPT was reported as readable: %+v", report)
		}
	}
}

func TestRecoveryGPTCopiesDisagree(t *testing.T) {
	const sectorBytes = 512
	disk := recoveryTestGPT(sectorBytes, 1<<20)
	last := len(disk) - sectorBytes
	header := disk[last:]
	header[56] ^= 1
	clear(header[16:20])
	binary.LittleEndian.PutUint32(header[16:20], crc32.ChecksumIEEE(header[:92]))
	table := inspectRecoveryPartitions(bytes.NewReader(disk), uint64(len(disk)))
	if !table.valid(uint64(len(disk))) || table.State != "conflict" || len(table.Partitions) != 0 {
		t.Fatalf("conflicting GPT copies were reported as readable: %+v", table)
	}
}

func putRecoveryMBREntry(sector []byte, index int, kind byte, start, count uint32) {
	entry := sector[446+16*index:]
	entry[4] = kind
	binary.LittleEndian.PutUint32(entry[8:12], start)
	binary.LittleEndian.PutUint32(entry[12:16], count)
}

func TestRecoveryExtendedMBR(t *testing.T) {
	disk := make([]byte, 1<<20)
	ebr1, ebr2 := disk[100*512:], disk[132*512:]
	for _, block := range [][]byte{disk, ebr1, ebr2} {
		block[510], block[511] = 0x55, 0xaa
	}
	putRecoveryMBREntry(disk, 0, 0x83, 8, 50)
	putRecoveryMBREntry(disk, 1, 0x0f, 100, 800)
	putRecoveryMBREntry(ebr1, 0, 0x83, 1, 12)
	putRecoveryMBREntry(ebr1, 1, 0x0f, 32, 768)
	putRecoveryMBREntry(ebr2, 0, 0x83, 1, 20)

	table := inspectRecoveryPartitions(bytes.NewReader(disk), uint64(len(disk)))
	if !table.valid(uint64(len(disk))) || table.Scheme != "mbr" || table.State != "readable" || len(table.Partitions) != 3 ||
		table.Partitions[1].Number != 5 || table.Partitions[1].Start != 101 ||
		table.Partitions[2].Number != 6 || table.Partitions[2].Start != 133 {
		t.Fatalf("incorrect logical partition list: %+v", table)
	}
	putRecoveryMBREntry(ebr2, 1, 0x0f, 32, 768)
	if table := inspectRecoveryPartitions(bytes.NewReader(disk), uint64(len(disk))); table.State != "damaged" ||
		len(table.Partitions) != 0 {
		t.Fatalf("cyclic extended partition chain passed validation: %+v", table)
	}
}

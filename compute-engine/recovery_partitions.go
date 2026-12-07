package compute

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
)

const maxRecoveryPartitionEntries = 1024

type RecoveryPartitionTable struct {
	Scheme      string              `json:"scheme"`
	State       string              `json:"state"`
	SectorBytes uint64              `json:"sectorBytes,omitempty"`
	Partitions  []RecoveryPartition `json:"partitions,omitempty"`
}

type RecoveryPartition struct {
	Number  int    `json:"number"`
	Start   uint64 `json:"startSector,string"`
	Sectors uint64 `json:"sectors,string"`
	Type    string `json:"type"`
	Name    string `json:"name,omitempty"`
}

func (table RecoveryPartitionTable) valid(capacity uint64) bool {
	switch table.State {
	case "not-found", "unavailable":
		return table.Scheme == "unknown" && table.SectorBytes == 0 && len(table.Partitions) == 0
	case "damaged", "conflict":
		if len(table.Partitions) != 0 {
			return false
		}
		return table.Scheme == "gpt" && (table.SectorBytes == 0 || table.SectorBytes == 512 || table.SectorBytes == 4096) ||
			table.Scheme == "mbr" && table.SectorBytes == 512 && table.State == "damaged"
	case "readable", "primary-only", "backup-only":
	default:
		return false
	}
	if table.Scheme != "gpt" && table.Scheme != "mbr" ||
		table.SectorBytes != 512 && table.SectorBytes != 4096 ||
		table.Scheme == "mbr" && (table.SectorBytes != 512 || table.State != "readable") ||
		len(table.Partitions) > maxRecoveryPartitionEntries {
		return false
	}
	limit := capacity / table.SectorBytes
	lastNumber := 0
	for _, part := range table.Partitions {
		if part.Number <= lastNumber || part.Start == 0 || part.Start >= limit ||
			part.Sectors == 0 || part.Sectors > limit-part.Start ||
			part.Name != recoveryPartitionName(part.Name) || len(part.Name) > 144 {
			return false
		}
		if table.Scheme == "gpt" && !ValidID(part.Type) || table.Scheme == "mbr" &&
			(len(part.Type) != 4 || part.Type[:2] != "0x" || strings.IndexFunc(part.Type[2:], func(r rune) bool {
				return !strings.ContainsRune("0123456789abcdef", r)
			}) >= 0 || part.Name != "") {
			return false
		}
		lastNumber = part.Number
	}
	return recoveryPartitionsDisjoint(table.Partitions)
}

func recoveryPartitionsDisjoint(parts []RecoveryPartition) bool {
	sorted := slices.Clone(parts)
	slices.SortFunc(sorted, func(a, b RecoveryPartition) int {
		if a.Start < b.Start {
			return -1
		}
		if a.Start > b.Start {
			return 1
		}
		return 0
	})
	var end uint64
	for _, part := range sorted {
		if part.Sectors == 0 || part.Start < end {
			return false
		}
		end = part.Start + part.Sectors
	}
	return true
}

func inspectRecoveryPartitions(disk io.ReaderAt, capacity uint64) RecoveryPartitionTable {
	missing := RecoveryPartitionTable{Scheme: "unknown", State: "not-found"}
	if capacity < 512 {
		return missing
	}
	var mbr [512]byte
	if _, err := disk.ReadAt(mbr[:], 0); err != nil {
		return RecoveryPartitionTable{Scheme: "unknown", State: "unavailable"}
	}
	mbrSignature := mbr[510] == 0x55 && mbr[511] == 0xaa
	protective, legacy := false, false
	if mbrSignature {
		for i := range 4 {
			kind := mbr[446+16*i+4]
			protective = protective || kind == 0xee
			legacy = legacy || kind != 0 && kind != 0xee
		}
	}

	var gpt *RecoveryPartitionTable
	for _, sectorBytes := range []uint64{512, 4096} {
		table, found := inspectRecoveryGPT(disk, capacity, sectorBytes, legacy && !protective)
		if !found {
			continue
		}
		if gpt != nil {
			return RecoveryPartitionTable{Scheme: "gpt", State: "conflict"}
		}
		gpt = &table
	}
	if gpt != nil {
		return *gpt
	}
	if protective {
		return RecoveryPartitionTable{Scheme: "gpt", State: "damaged"}
	}
	if legacy {
		return inspectRecoveryMBR(disk, mbr[:], capacity/512)
	}
	return missing
}

type recoveryGPTCopy struct {
	signature bool
	usable    bool
	first     uint64
	last      uint64
	diskGUID  [16]byte
	entries   []byte
	parts     []RecoveryPartition
}

func inspectRecoveryGPT(disk io.ReaderAt, capacity, sectorBytes uint64, legacyMBR bool) (RecoveryPartitionTable, bool) {
	limit := capacity / sectorBytes
	if limit < 4 || capacity%sectorBytes != 0 {
		return RecoveryPartitionTable{}, false
	}
	primary := readRecoveryGPT(disk, sectorBytes, 1, limit-1)
	if legacyMBR && !primary.signature {
		// A conventional MBR may have been written over an earlier GPT.
		return RecoveryPartitionTable{}, false
	}
	backup := readRecoveryGPT(disk, sectorBytes, limit-1, 1)
	if !primary.signature && !backup.signature {
		return RecoveryPartitionTable{}, false
	}
	table := RecoveryPartitionTable{Scheme: "gpt", State: "damaged", SectorBytes: sectorBytes}
	switch {
	case primary.usable && backup.usable:
		if primary.first != backup.first || primary.last != backup.last || primary.diskGUID != backup.diskGUID ||
			!bytes.Equal(primary.entries, backup.entries) || !slices.Equal(primary.parts, backup.parts) {
			table.State = "conflict"
		} else {
			table.State, table.Partitions = "readable", primary.parts
		}
	case primary.usable:
		table.State, table.Partitions = "primary-only", primary.parts
	case backup.usable:
		table.State, table.Partitions = "backup-only", backup.parts
	}
	return table, true
}

func readRecoveryGPT(disk io.ReaderAt, sectorBytes, headerLBA, alternateLBA uint64) recoveryGPTCopy {
	const minimumHeader = 92
	var result recoveryGPTCopy
	header := make([]byte, int(sectorBytes))
	if _, err := disk.ReadAt(header, int64(headerLBA*sectorBytes)); err != nil || string(header[:8]) != "EFI PART" {
		return result
	}
	result.signature = true
	le := binary.LittleEndian
	headerSize := le.Uint32(header[12:16])
	if headerSize < minimumHeader || uint64(headerSize) > sectorBytes || le.Uint32(header[8:12]) != 0x00010000 ||
		le.Uint32(header[20:24]) != 0 || le.Uint64(header[24:32]) != headerLBA || le.Uint64(header[32:40]) != alternateLBA {
		return result
	}
	headerCRC := le.Uint32(header[16:20])
	clear(header[16:20])
	if crc32.ChecksumIEEE(header[:headerSize]) != headerCRC {
		return result
	}

	result.first = le.Uint64(header[40:48])
	result.last = le.Uint64(header[48:56])
	copy(result.diskGUID[:], header[56:72])
	lastBlock := max(headerLBA, alternateLBA)
	if result.first < 2 || result.first > result.last || result.last >= lastBlock || result.diskGUID == [16]byte{} {
		return result
	}
	entryLBA := le.Uint64(header[72:80])
	count := le.Uint32(header[80:84])
	entryBytes := le.Uint32(header[84:88])
	if count == 0 || count > maxRecoveryPartitionEntries || entryBytes < 128 || entryBytes > 4096 || entryBytes&(entryBytes-1) != 0 {
		return result
	}
	length := uint64(count) * uint64(entryBytes)
	blocks := (length + sectorBytes - 1) / sectorBytes
	begin, end := uint64(2), result.first
	if headerLBA != 1 {
		begin, end = result.last+1, headerLBA
	}
	if entryLBA < begin || entryLBA >= end || blocks > end-entryLBA {
		return result
	}
	data := make([]byte, int(blocks*sectorBytes))
	if _, err := disk.ReadAt(data, int64(entryLBA*sectorBytes)); err != nil {
		return result
	}
	entries := data[:length]
	if crc32.ChecksumIEEE(entries) != le.Uint32(header[88:92]) {
		return result
	}
	parts := make([]RecoveryPartition, 0)
	identities := make(map[[16]byte]bool)
	for index := range count {
		entry := entries[index*entryBytes : (index+1)*entryBytes]
		if [16]byte(entry[:16]) == [16]byte{} {
			continue
		}
		identity := [16]byte(entry[16:32])
		first, last := le.Uint64(entry[32:40]), le.Uint64(entry[40:48])
		if identity == [16]byte{} || identities[identity] || first < result.first || last < first || last > result.last {
			return result
		}
		identities[identity] = true
		var units [36]uint16
		var unitCount int
		for i := range units {
			units[i] = le.Uint16(entry[56+i*2:])
			if units[i] == 0 {
				break
			}
			unitCount++
		}
		parts = append(parts, RecoveryPartition{Number: int(index) + 1, Start: first, Sectors: last - first + 1,
			Type: recoveryGPTGUID(entry[:16]), Name: recoveryPartitionName(string(utf16.Decode(units[:unitCount])))})
	}
	if recoveryPartitionsDisjoint(parts) {
		result.usable, result.entries, result.parts = true, entries, parts
	}
	return result
}

func recoveryGPTGUID(raw []byte) string {
	le := binary.LittleEndian
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%x", le.Uint32(raw[:4]), le.Uint16(raw[4:6]), le.Uint16(raw[6:8]),
		binary.BigEndian.Uint16(raw[8:10]), raw[10:16])
}

func recoveryPartitionName(name string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name))
}

func inspectRecoveryMBR(disk io.ReaderAt, mbr []byte, limit uint64) RecoveryPartitionTable {
	table := RecoveryPartitionTable{Scheme: "mbr", State: "damaged", SectorBytes: 512}
	var primary, parts []RecoveryPartition
	var extended RecoveryPartition
	for i := range 4 {
		part, kind, ok := readRecoveryMBREntry(mbr[446+16*i:], i+1, 0, limit)
		if !ok {
			return table
		}
		if kind == 0 {
			continue
		}
		primary = append(primary, part)
		if recoveryExtendedMBRType(kind) {
			if extended.Sectors != 0 {
				return table
			}
			extended = part
			continue
		}
		parts = append(parts, part)
	}
	if !recoveryPartitionsDisjoint(primary) {
		return table
	}
	if extended.Sectors != 0 {
		logical, ok := inspectRecoveryExtendedMBR(disk, extended)
		if !ok {
			return table
		}
		parts = append(parts, logical...)
	}
	table.State, table.Partitions = "readable", parts
	return table
}

func readRecoveryMBREntry(entry []byte, number int, base, limit uint64) (RecoveryPartition, byte, bool) {
	kind := entry[4]
	if kind == 0 {
		return RecoveryPartition{}, 0, true
	}
	relative := uint64(binary.LittleEndian.Uint32(entry[8:12]))
	sectors := uint64(binary.LittleEndian.Uint32(entry[12:16]))
	start := base + relative
	if relative == 0 || start >= limit || sectors == 0 || sectors > limit-start || entry[0] != 0 && entry[0] != 0x80 {
		return RecoveryPartition{}, kind, false
	}
	return RecoveryPartition{Number: number, Start: start, Sectors: sectors, Type: fmt.Sprintf("0x%02x", kind)}, kind, true
}

func recoveryExtendedMBRType(kind byte) bool {
	return kind == 0x05 || kind == 0x0f || kind == 0x85
}

func inspectRecoveryExtendedMBR(disk io.ReaderAt, extended RecoveryPartition) ([]RecoveryPartition, bool) {
	const maxLogical = 128
	base, limit := extended.Start, extended.Start+extended.Sectors
	next := base
	var entries []RecoveryPartition
	seen := make(map[uint64]bool)
	for len(entries) < maxLogical {
		var mbr [512]byte
		if seen[next] || next < base || next >= limit {
			return nil, false
		}
		seen[next] = true
		if _, err := disk.ReadAt(mbr[:], int64(next*512)); err != nil || mbr[510] != 0x55 || mbr[511] != 0xaa {
			return nil, false
		}
		part, kind, ok := readRecoveryMBREntry(mbr[446:], len(entries)+5, next, limit)
		if !ok || kind == 0 || kind == 0xee || recoveryExtendedMBRType(kind) || mbr[482] != 0 || mbr[498] != 0 {
			return nil, false
		}
		entries = append(entries, part)
		link, kind, ok := readRecoveryMBREntry(mbr[462:], 0, base, limit)
		if !ok || kind != 0 && !recoveryExtendedMBRType(kind) {
			return nil, false
		}
		if kind == 0 {
			if !recoveryPartitionsDisjoint(entries) {
				return nil, false
			}
			for location := range seen {
				for _, item := range entries {
					if location >= item.Start && location-item.Start < item.Sectors {
						return nil, false
					}
				}
			}
			return entries, true
		}
		next = link.Start
	}
	return nil, false
}

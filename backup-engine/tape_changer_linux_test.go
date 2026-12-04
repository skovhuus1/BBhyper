package backup

import (
	"errors"
	"testing"
)

func TestTapeChangerChecksSlotAndBarcode(t *testing.T) {
	reading := []byte("Storage Changer /dev/sg3:2 Drives, 4 Slots ( 1 Import/Export )\n" +
		"Data Transfer Element 0:Full (Storage Element 1 Loaded):VolumeTag = FIRST-L9\n" +
		"Data Transfer Element 1:Empty\n" +
		" Storage Element 1:Empty\n" +
		" Storage Element 2:Full :VolumeTag=LAST-L9\n" +
		" Storage Element 3:Full\n" +
		" Storage Element 4 IMPORT/EXPORT:Full :VolumeTag=LAST-L9\n")
	status, err := parseTapeChanger(reading)
	if err != nil {
		t.Fatal(err)
	}
	if slot, ok := status.source("LAST-L9"); !ok || slot != 2 {
		t.Fatalf("normal carousel slot returned %d, %t", slot, ok)
	}
	if slot, ok := status.source("UNKNOWN"); ok || slot != 0 {
		t.Fatal("an unknown library barcode was accepted")
	}
	if slot, err := status.unload(0, "FIRST-L9"); slot != 1 || err != nil {
		t.Fatalf("original empty slot was not verified: %d, %v", slot, err)
	}
	if _, err := status.unload(0, "LAST-L9"); !errors.Is(err, ErrTapeVolumeNeeded) {
		t.Fatalf("unload of another cartridge was accepted: %v", err)
	}
	status.slots[3] = tapeChangerCartridge{full: true, label: "LAST-L9"}
	if slot, ok := status.source("LAST-L9"); ok || slot != 0 {
		t.Fatal("duplicate library barcode was accepted")
	}
	status.slots[1] = tapeChangerCartridge{full: true, label: "OTHER-L9"}
	if _, err := status.unload(0, "FIRST-L9"); !errors.Is(err, ErrTapeVolumeNeeded) {
		t.Fatalf("occupied return slot was accepted: %v", err)
	}
}

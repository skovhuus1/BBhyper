package storage

import (
	"fmt"
	"testing"
)

func TestRecoveryVMVolumesFlagMigrationRecordsAndSkipUnownedVolumes(t *testing.T) {
	const owner = "fb2c98a9-e908-4d4a-a72c-2cb1ab76209d"
	const other = "415518c5-ec84-4560-863b-b98d9a83b250"
	row := func(pool, name, guid, property, copy, retired string) string {
		return fmt.Sprintf("%s/%s\t%s\t1073741824\t65536\toff\t%s\t%s\t%s\n", pool, name, guid, property, copy, retired)
	}
	pools := map[string]recoveryPool{"source": {guid: "100"}, "target": {guid: "101"}}
	if err := readRecoveryPoolAccess("source\ton\ntarget\toff\n", pools); err != nil {
		t.Fatal(err)
	}
	lines := row("source", "bbhyper-vm-"+owner, "200", owner, "-", "-") +
		row("target", "bbhyper-vm-"+owner, "201", owner, other, "-") +
		row("target", "bbhyper-vm-"+other, "202", other, "-", owner) +
		row("source", "bbhyper-vm-"+other, "203", "-", "-", "-") +
		row("source", "unrelated", "204", owner, "-", "-")
	got, err := parseVMRecoveryVolumes(lines, pools)
	if err != nil || len(got) != 3 {
		t.Fatalf("recovery volumes = %+v, error = %v", got, err)
	}
	if got[0].VMID != owner || got[0].Ref != (VMVolumeRef{PoolGUID: "100", VolumeGUID: "200"}) ||
		got[0].SizeBytes != 1<<30 || !got[0].ReadOnly || got[0].MigrationRecord {
		t.Fatalf("lost the recovered volume identity: %+v", got[0])
	}
	for _, disk := range got[1:] {
		if !disk.MigrationRecord || disk.ReadOnly || disk.Ref.PoolGUID != "101" {
			t.Fatalf("migration provenance or pool identity lost: %+v", disk)
		}
	}
}

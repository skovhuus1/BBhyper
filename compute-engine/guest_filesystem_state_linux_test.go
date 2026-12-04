//go:build linux

package compute

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"virtualization-platform/backup-engine"
)

func TestSnapshotFirmwareRejectsChangedSource(t *testing.T) {
	vm := Definition{GuestFirmware: GuestFirmware{Mode: FirmwareUEFI, TPM2: true}}
	source := t.TempDir()
	put := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(source, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(source, backup.TPMDirectory), 0700); err != nil {
		t.Fatal(err)
	}
	put(backup.EFIName, "original EFI bytes")
	put(snapshotTPMState, "original permanent TPM bytes")
	put(backup.TPMDirectory+"/.lock", "")
	snapshot := blockSnapshot{ID: "17", Name: filesystemSnapshotName(NewID())}
	stage := t.TempDir()
	confirmed, files, err := stageGuestFilesystemFirmware(t.Context(), vm, source, stage, func() (blockSnapshot, error) {
		return snapshot, nil
	})
	if err != nil || confirmed != snapshot || len(files) != 2 || files[0].Name != backup.EFIName || files[1].Name != snapshotTPMState {
		t.Fatalf("stage firmware: %+v %+v %v", confirmed, files, err)
	}
	if _, err := os.Stat(filepath.Join(stage, backup.TPMDirectory, ".lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checkpoint copied the running TPM's lock file: %v", err)
	}
	_, _, err = stageGuestFilesystemFirmware(t.Context(), vm, source, t.TempDir(), func() (blockSnapshot, error) {
		put(snapshotTPMState+".tmp", "replacement permanent TPM bytes")
		if err := os.Rename(filepath.Join(source, snapshotTPMState+".tmp"), filepath.Join(source, snapshotTPMState)); err != nil {
			t.Fatal(err)
		}
		return snapshot, nil
	})
	if !errors.Is(err, ErrBackupSourceChanged) {
		t.Fatalf("snapshot accepted a replaced TPM state: %v", err)
	}
	_, _, err = stageGuestFilesystemFirmware(t.Context(), vm, source, t.TempDir(), func() (blockSnapshot, error) {
		put(backup.EFIName, "changed EFI bytes")
		return snapshot, nil
	})
	if !errors.Is(err, ErrBackupSourceChanged) {
		t.Fatalf("snapshot accepted modified EFI state: %v", err)
	}
}

package backup

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"filippo.io/age"
)

func TestBBHyperVirtualSCSITape(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_SCSI_TAPE") != "1" {
		t.Skip("run tests/native-scsi-tape.sh on a disposable Linux host")
	}
	ctx := t.Context()
	wantDrive, wantChanger := os.Getenv("BBHYPER_TEST_TAPE_DRIVE"), os.Getenv("BBHYPER_TEST_TAPE_LIBRARY")
	drives, err := ListTapeDrives(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var selected TapeDrive
	for _, drive := range drives {
		if resolved, err := filepath.EvalSymlinks(drive.Path); err == nil && resolved == wantDrive && drive.Model == "BBHVTLD" {
			selected = drive
		}
	}
	devices, err := ListTapeChangers()
	if err != nil {
		t.Fatal(err)
	}
	var library TapeChanger
	for _, candidate := range devices {
		if candidate.Path == wantChanger && candidate.Model == "BBHVTLC" {
			library = candidate
		}
	}
	if selected.ID == "" || library.ID == "" {
		t.Fatalf("the isolated SCSI drive and changer were not discovered: drive=%t library=%t", selected.ID != "", library.ID != "")
	}
	const (
		setID  = "d1fced3f-5fec-44ca-976b-3a7ff825ae3d"
		source = "9eb91ec6-dafd-43c9-84aa-1b9648f700e0"
	)
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	config, state := tapeTestPrivateDirectory(t), tapeTestPrivateDirectory(t)
	registration := TapeRepositoryRegistration{RepositoryID: setID, Name: "Virtual SCSI archive", DriveID: selected.ID,
		RecoveryIdentity: identity.String(), Changer: &TapeChangerBinding{ID: library.ID}}
	if err := registerTapeRepository(ctx, config, state, registration); err != nil {
		t.Fatal(err)
	}
	profile, err := registeredTapeProfile(config, setID)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := connectTapeRepository(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	repository.state = state
	sourcePath := tapeTestPrivateDirectory(t)
	if err := Initialize(sourcePath); err != nil {
		t.Fatal(err)
	}
	if err := registerManagedRepository(config, ManagedRepository{ID: source, Name: "Virtual VM", Path: sourcePath}); err != nil {
		t.Fatal(err)
	}
	local, err := OpenRepository(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	registry, err := openDirectory(config)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	samples := []struct {
		volumeID string
		label    string
		pointID  string
		slot     uint32
		point    RecoveryPoint
	}{
		{"a1600a06-6135-4635-82d0-76e69eca7cf2", "BBHFIRST", chunkTestFull, 1, RecoveryPoint{}},
		{"f81bf10e-bd30-4866-ab6b-1e1dcf121ea9", "BBHLAST", "42c3cdfb-eb74-40ec-a8b8-2e4fff660bb3", 2, RecoveryPoint{}},
	}
	for index := range samples {
		item := &samples[index]
		if err := runTapeChangerMotion(ctx, library.Path, "load", item.slot, 0); err != nil {
			t.Fatal(err)
		}
		command := TapeVolumeCommand{RepositoryID: setID, Action: "label", VolumeID: item.volumeID, Label: item.label,
			Capacity: 1 << 30, ConfirmBlank: true}
		result, err := repository.operate(command)
		if err != nil || result.Volume.ID != item.volumeID || result.Volume.Sequence != uint32(index+1) {
			t.Fatalf("label virtual SCSI cartridge %s: %+v, %v", item.label, result, err)
		}
		payload := bytes.Repeat([]byte{0xac, byte(index)}, (256<<10)/2)
		item.point = publishChunkTestPoint(t, local, item.pointID, bytes.NewReader(payload), uint64(len(payload)), nil, nil)
		copied, err := copyPointOffsite(ctx, registry, repository, CopyRequest{DestinationRepositoryID: setID,
			VerificationRequest: VerificationRequest{RepositoryID: source, PointID: item.pointID, ManifestSHA256: item.point.SHA256}})
		if err != nil || copied.ManifestSHA256 != item.point.SHA256 || copied.Reused {
			t.Fatalf("copy to virtual SCSI cartridge %s: %+v, %v", item.label, copied, err)
		}
		if _, err := repository.operate(TapeVolumeCommand{RepositoryID: setID, Action: "eject"}); err != nil {
			t.Fatalf("eject %s: %v", item.label, err)
		}
	}
	recovery := *repository
	recovery.state = tapeTestPrivateDirectory(t)
	if err := initializeTapeCatalog(recovery.state, setID); err != nil {
		t.Fatal(err)
	}
	for _, item := range samples {
		if receipt, err := repository.operate(TapeVolumeCommand{RepositoryID: setID, Action: "load", VolumeID: item.volumeID}); err != nil || receipt.Volume.ID != item.volumeID {
			t.Fatalf("load %s: %+v, %v", item.label, receipt, err)
		}
		if receipt, err := recovery.operate(TapeVolumeCommand{RepositoryID: setID, Action: "import"}); err != nil || receipt.PointCount != 1 {
			t.Fatalf("import %s: %+v, %v", item.label, receipt, err)
		}
		targetPath := tapeTestPrivateDirectory(t)
		if err := Initialize(targetPath); err != nil {
			t.Fatal(err)
		}
		target, err := OpenRepository(targetPath)
		if err != nil {
			t.Fatal(err)
		}
		defer target.Close()
		stage, err := target.Begin(item.pointID)
		if err != nil {
			t.Fatal(err)
		}
		receipt, err := fetchPointIntoStage(ctx, &recovery, stage, CopyRequest{VerificationRequest: VerificationRequest{
			RepositoryID: setID, PointID: item.pointID, ManifestSHA256: item.point.SHA256,
		}})
		stage.Close()
		if err != nil || receipt.ManifestSHA256 != item.point.SHA256 {
			t.Fatalf("restore %s: %+v, %v", item.label, receipt, err)
		}
		restored, err := target.OpenPoint(item.pointID)
		if err != nil {
			t.Fatal(err)
		}
		if err := restored.Verify(ctx); err != nil {
			restored.Close()
			t.Fatal(err)
		}
		restored.Close()
	}
	catalog, err := recovery.catalog()
	if err != nil || len(catalog.Volumes) != 2 || len(catalog.Points) != 2 || catalog.ActiveVolume != "" {
		t.Fatalf("catalog recovered through the SCSI driver: %+v, %v", catalog, err)
	}
}

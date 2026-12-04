package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"filippo.io/age"
)

func TestBBHyperTapeMediaSetRotationAndRecovery(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root-owned backup and tape catalogs")
	}
	ctx := t.Context()
	const (
		setID   = "0906aee1-c69a-4a05-8136-fde8ed9cde86"
		firstID = "a1600a06-6135-4635-82d0-76e69eca7cf2"
		lastID  = "f81bf10e-bd30-4866-ab6b-1e1dcf121ea9"
		source  = "9eb91ec6-dafd-43c9-84aa-1b9648f700e0"
	)
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	config, state := tapeTestPrivateDirectory(t), tapeTestPrivateDirectory(t)
	setup := TapeRepositoryRegistration{RepositoryID: setID, Name: "Yearly archive", DriveID: strings.Repeat("a", 64),
		RecoveryIdentity: identity.String()}
	if err := registerTapeRepository(ctx, config, state, setup); err != nil {
		t.Fatal(err)
	}
	profile, err := registeredTapeProfile(config, setID)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := readOffsiteKeys(profile.IdentityFile)
	if err != nil {
		t.Fatal(err)
	}
	first, last := new(tapeFixtureVolume), new(tapeFixtureVolume)
	var loaded *tapeFixtureVolume
	open := func(_ context.Context, id string, write bool) (sequentialTape, error) {
		if id != setup.DriveID {
			return nil, ErrTapeDriveUnavailable
		}
		if loaded == nil {
			return nil, ErrTapeVolumeNeeded
		}
		return &tapeFixtureDrive{loaded: &loaded, volume: loaded, write: write}, nil
	}
	repository := &tapeRepository{ctx: ctx, profile: profile, state: state, keys: keys, open: open}
	label := func(id, name string) TapeVolumeResult {
		t.Helper()
		result, err := repository.operate(TapeVolumeCommand{RepositoryID: setID, Action: "label", VolumeID: id, Label: name,
			Capacity: 1 << 30, ConfirmBlank: true})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	sourcePath := tapeTestPrivateDirectory(t)
	if err := Initialize(sourcePath); err != nil {
		t.Fatal(err)
	}
	if err := registerManagedRepository(config, ManagedRepository{ID: source, Name: "VM fixture", Path: sourcePath}); err != nil {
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
	disk := make([]byte, 256<<10)
	copy(disk, "fixture disk that must survive a BBHyper tape archive")
	firstPoint := publishChunkTestPoint(t, local, chunkTestFull, bytes.NewReader(disk), uint64(len(disk)), nil, nil)
	disk[255<<10] = 217
	lastPoint := publishChunkTestPoint(t, local, "42c3cdfb-eb74-40ec-a8b8-2e4fff660bb3", bytes.NewReader(disk), uint64(len(disk)), nil, nil)
	copyPoint := func(point RecoveryPoint, reused bool) {
		t.Helper()
		input := CopyRequest{DestinationRepositoryID: setID, VerificationRequest: VerificationRequest{RepositoryID: source,
			PointID: point.Manifest.ID, ManifestSHA256: point.SHA256}}
		receipt, err := copyPointOffsite(ctx, registry, repository, input)
		if err != nil || receipt.Reused != reused || receipt.ManifestSHA256 != point.SHA256 {
			t.Fatalf("write tape archive: %+v, %v", receipt, err)
		}
	}
	foreign := bytes.Repeat([]byte{0xac}, tapeBlockSize)
	loaded = &tapeFixtureVolume{files: [][]byte{bytes.Clone(foreign)}}
	if _, err := repository.operate(TapeVolumeCommand{RepositoryID: setID, Action: "label", VolumeID: firstID,
		Label: "FIRST-L9", ConfirmBlank: true}); !errors.Is(err, ErrTapeMedia) || len(loaded.files) != 1 || !bytes.Equal(loaded.files[0], foreign) {
		t.Fatalf("foreign media was considered blank: %v", err)
	}
	loaded = first
	if volume := label(firstID, "FIRST-L9").Volume; volume.Sequence != 1 {
		t.Fatalf("first volume sequence: %d", volume.Sequence)
	}
	before, err := repository.catalog()
	if err != nil {
		t.Fatal(err)
	}
	copyPoint(firstPoint, false)
	if len(first.files) != 2 || !bytes.Contains(first.files[1], []byte("age-encryption.org/v1")) ||
		bytes.Contains(first.files[1], disk[:40]) {
		t.Fatal("first volume has no single encrypted archive")
	}
	index, err := openTapeCatalog(state, setID)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveTapeCatalog(index, before); err != nil {
		t.Fatal(err)
	}
	index.Close()
	copyPoint(firstPoint, true)
	if len(first.files) != 2 {
		t.Fatal("retry after lost catalog confirmation rewrote media")
	}
	if _, err := repository.operate(TapeVolumeCommand{RepositoryID: setID, Action: "eject"}); err != nil || loaded != nil {
		t.Fatalf("first volume eject: %v", err)
	}
	loaded = last
	if volume := label(lastID, "LAST-L9").Volume; volume.Sequence != 2 {
		t.Fatalf("last volume sequence: %d", volume.Sequence)
	}
	copyPoint(lastPoint, false)
	original, err := repository.catalog()
	if err != nil || len(original.Volumes) != 2 || !original.Volumes[0].Closed || original.ActiveVolume != lastID {
		t.Fatalf("catalog after rotation: %+v, %v", original, err)
	}
	input := VerificationRequest{RepositoryID: setID, PointID: firstPoint.Manifest.ID, ManifestSHA256: firstPoint.SHA256}
	if _, err := repository.readPoint(offsiteObjectName(input.PointID), input, nil); !errors.Is(err, ErrTapeVolumeNeeded) {
		t.Fatalf("first volume was read from the last cartridge: %v", err)
	}
	recovery := *repository
	recovery.state = tapeTestPrivateDirectory(t)
	if err := initializeTapeCatalog(recovery.state, setID); err != nil {
		t.Fatal(err)
	}
	// Recover in reverse order to prove catalog registration follows media sequence.
	for _, sample := range []struct {
		media *tapeFixtureVolume
		point RecoveryPoint
	}{{last, lastPoint}, {first, firstPoint}} {
		loaded = sample.media
		imported, err := recovery.operate(TapeVolumeCommand{RepositoryID: setID, Action: "import"})
		if err != nil || imported.PointCount != 1 {
			t.Fatalf("read catalog from media: %+v, %v", imported, err)
		}
		path := tapeTestPrivateDirectory(t)
		if err := Initialize(path); err != nil {
			t.Fatal(err)
		}
		restore, err := OpenRepository(path)
		if err != nil {
			t.Fatal(err)
		}
		defer restore.Close()
		request := CopyRequest{VerificationRequest: VerificationRequest{RepositoryID: setID,
			PointID: sample.point.Manifest.ID, ManifestSHA256: sample.point.SHA256}}
		stage, err := restore.Begin(request.PointID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fetchPointIntoStage(ctx, &recovery, stage, request); err != nil {
			t.Fatal(err)
		}
		stage.Close()
		restored, err := restore.OpenPoint(request.PointID)
		if err != nil {
			t.Fatal(err)
		}
		defer restored.Close()
		if err := restored.Verify(ctx); err != nil || restored.SHA256 != sample.point.SHA256 {
			t.Fatalf("recovered point digest or data did not match: %v", err)
		}
	}
	rebuilt, err := recovery.catalog()
	if err != nil || len(rebuilt.Volumes) != 2 || len(rebuilt.Points) != 2 || rebuilt.Volumes[0].ID != firstID ||
		rebuilt.Volumes[1].ID != lastID || rebuilt.ActiveVolume != "" {
		t.Fatalf("recovery catalog: %+v, %v", rebuilt, err)
	}
	first.files[1][tapeBlockSize+90] ^= 1
	if _, err := recovery.readPoint(offsiteObjectName(input.PointID), input, nil); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("corrupted tape payload passed verification: %v", err)
	}
}

func tapeTestPrivateDirectory(t *testing.T) string {
	t.Helper()
	path := t.TempDir()
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

type tapeFixtureVolume struct {
	files [][]byte
}

type tapeFixtureDrive struct {
	volume *tapeFixtureVolume
	loaded **tapeFixtureVolume
	write  bool
	file   uint32
	offset int
	buffer bytes.Buffer
}

func (d *tapeFixtureDrive) Read(dst []byte) (int, error) {
	if int(d.file) >= len(d.volume.files) || d.offset == len(d.volume.files[d.file]) {
		return 0, io.EOF
	}
	copyCount := copy(dst, d.volume.files[d.file][d.offset:])
	d.offset += copyCount
	return copyCount, nil
}

func (d *tapeFixtureDrive) Write(data []byte) (int, error) {
	if !d.write || d.file != uint32(len(d.volume.files)) || len(data) != tapeBlockSize {
		return 0, ErrTapePosition
	}
	return d.buffer.Write(data)
}

func (d *tapeFixtureDrive) Close() error { return nil }

func (d *tapeFixtureDrive) position(_ context.Context, file uint32) error {
	if file > uint32(len(d.volume.files)) || d.buffer.Len() != 0 {
		return ErrTapePosition
	}
	d.file, d.offset = file, 0
	return nil
}

func (d *tapeFixtureDrive) appendPosition(ctx context.Context) (uint32, error) {
	file := uint32(len(d.volume.files))
	return file, d.position(ctx, file)
}

func (d *tapeFixtureDrive) filemark(ctx context.Context) error {
	if d.buffer.Len() == 0 {
		return ErrTapeMedia
	}
	d.volume.files = append(d.volume.files, bytes.Clone(d.buffer.Bytes()))
	d.buffer.Reset()
	return d.position(ctx, uint32(len(d.volume.files)))
}

func (d *tapeFixtureDrive) eject(context.Context) error {
	*d.loaded = nil
	return nil
}

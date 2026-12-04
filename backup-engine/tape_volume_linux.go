package backup

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"filippo.io/age"
	"golang.org/x/sys/unix"
)

func loadedTapeVolume(ctx context.Context, drive sequentialTape) (TapeVolume, error) {
	if err := drive.position(ctx, 0); err != nil {
		return TapeVolume{}, err
	}
	volume, err := readTapeVolume(drive)
	if err != nil {
		return TapeVolume{}, err
	}
	var trailing [tapeBlockSize]byte
	if n, err := drive.Read(trailing[:]); n != 0 || err != io.EOF {
		return TapeVolume{}, errors.Join(ErrTapeMedia, err)
	}
	return volume, nil
}

func labelTapeVolume(ctx context.Context, drive sequentialTape, volume TapeVolume) (TapeVolume, error) {
	if !volume.valid() {
		return TapeVolume{}, ErrTapeMedia
	}
	current, err := loadedTapeVolume(ctx, drive)
	if err == nil {
		if current.SetID != volume.SetID || current.ID != volume.ID || current.Label != volume.Label ||
			current.Sequence != volume.Sequence || current.Capacity != volume.Capacity {
			return TapeVolume{}, ErrTapeMedia
		}
		return current, nil
	}
	if !errors.Is(err, io.EOF) && !errors.Is(err, unixTapeBlank) {
		physical, ok := drive.(*linuxTape)
		if !ok || (!errors.Is(err, ErrTapeMedia) && !errors.Is(err, unix.EIO)) {
			return TapeVolume{}, err
		}
		blank, probeErr := physical.confirmBlank(ctx)
		if probeErr != nil || !blank {
			return TapeVolume{}, errors.Join(err, probeErr)
		}
	}
	end, err := drive.appendPosition(ctx)
	if err != nil || end != 0 {
		return TapeVolume{}, errors.Join(ErrTapeCatalogChanged, err)
	}
	if err := writeTapeVolume(drive, volume); err != nil {
		return TapeVolume{}, err
	}
	if err := drive.filemark(ctx); err != nil {
		return TapeVolume{}, err
	}
	confirmed, err := loadedTapeVolume(ctx, drive)
	if err != nil || !sameTapeVolume(confirmed, volume) {
		return TapeVolume{}, errors.Join(ErrTapeMedia, err)
	}
	return confirmed, nil
}

func verifiedTapePoint(ctx context.Context, drive sequentialTape, volume TapeVolume, expected tapePointRecord, stage *Stage, identities ...age.Identity) (Manifest, error) {
	if err := drive.position(ctx, expected.File); err != nil {
		return Manifest{}, err
	}
	record, err := readTapePointRecord(drive)
	if err != nil || record.SetID != volume.SetID || record.VolumeID != volume.ID || !sameTapePoint(record, expected) {
		return Manifest{}, errors.Join(ErrTapeCatalogChanged, err)
	}
	return verifyTapePointPayload(ctx, drive, record, stage, identities...)
}

func sameTapePoint(left, right tapePointRecord) bool {
	return left.SetID == right.SetID && left.VolumeID == right.VolumeID && left.File == right.File &&
		left.PointID == right.PointID && left.ManifestSHA256 == right.ManifestSHA256 &&
		left.ArchiveSHA256 == right.ArchiveSHA256 && left.Bytes == right.Bytes && left.CreatedAt.Equal(right.CreatedAt)
}

func verifyTapePointPayload(ctx context.Context, drive sequentialTape, record tapePointRecord, stage *Stage, identities ...age.Identity) (Manifest, error) {
	payload := readTapePayload(ctx, drive, record)
	manifest, err := readOffsiteArchive(ctx, payload, record.PointID, record.ManifestSHA256, stage, identities...)
	if err != nil {
		return Manifest{}, err
	}
	n, err := Copy(ctx, io.Discard, payload)
	if err != nil || n != 0 {
		return Manifest{}, errors.Join(ErrIntegrity, err)
	}
	return manifest, nil
}

func reconcileTapeVolume(ctx context.Context, drive sequentialTape, catalog *tapeCatalogState, volume TapeVolume, identities ...age.Identity) (bool, error) {
	next, _ := catalog.volumeUsage(volume.ID)
	end, err := drive.appendPosition(ctx)
	if err != nil || end < next || end-next > tapePointLimit {
		return false, errors.Join(ErrTapeCatalogChanged, err)
	}
	for file := next; file < end; file++ {
		if err := drive.position(ctx, file); err != nil {
			return false, err
		}
		record, err := readTapePointRecord(drive)
		if err != nil || record.SetID != volume.SetID || record.VolumeID != volume.ID || record.File != file {
			return false, errors.Join(ErrTapeCatalogChanged, err)
		}
		if _, err := verifyTapePointPayload(ctx, drive, record, nil, identities...); err != nil {
			return false, err
		}
		if err := catalog.addPoint(record); err != nil {
			return false, err
		}
	}
	return end != next, nil
}

func newTapeLabel(set, volume, label string, sequence uint32, capacity uint64) TapeVolume {
	return TapeVolume{SetID: set, ID: volume, Label: label, Sequence: sequence, Capacity: capacity, CreatedAt: time.Now().UTC()}
}

func nextTapeLabel(catalog tapeCatalogState, id, label string, capacity uint64) (TapeVolume, error) {
	if index := catalog.volume(id); index >= 0 {
		existing := catalog.Volumes[index]
		if existing.ID != catalog.ActiveVolume || existing.Label != label || existing.Capacity != capacity {
			return TapeVolume{}, ErrTapeCatalogChanged
		}
		return existing.TapeVolume, nil
	}
	if len(catalog.Volumes) >= tapeVolumeLimit {
		return TapeVolume{}, ErrTapeSetFull
	}
	var sequence uint32 = 1
	if size := len(catalog.Volumes); size > 0 {
		sequence = catalog.Volumes[size-1].Sequence + 1
	}
	if sequence > 65535 {
		return TapeVolume{}, ErrTapeSetFull
	}
	for _, current := range catalog.Volumes {
		if current.Label == label {
			return TapeVolume{}, os.ErrExist
		}
	}
	return newTapeLabel(catalog.SetID, id, label, sequence, capacity), nil
}

package backup

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

const (
	tapeCatalogFile  = "catalog.json"
	tapeStateDir     = "/var/lib/bbhyper/tape"
	tapeCatalogLimit = 24 << 20
	tapeVolumeLimit  = 4096
	tapePointLimit   = 32767
)

var (
	ErrTapeCatalogChanged = errors.New("tape catalog and media position disagree")
	ErrTapeSetFull        = errors.New("the active tape volume has reached its configured capacity")
)

type tapeVolumeState struct {
	TapeVolume
	Closed bool `json:"closed"`
}

type tapeCatalogState struct {
	Version      int               `json:"version"`
	SetID        string            `json:"setId"`
	ActiveVolume string            `json:"activeVolume,omitempty"`
	Volumes      []tapeVolumeState `json:"volumes"`
	Points       []tapePointRecord `json:"points"`
}

func openTapeCatalog(state, set string) (*Repository, error) {
	if !ValidID(set) || !filepath.IsAbs(state) {
		return nil, ErrTapeMedia
	}
	return openDirectory(filepath.Join(state, set))
}

func initializeTapeCatalog(state, set string) error {
	if !ValidID(set) || !filepath.IsAbs(state) {
		return ErrTapeMedia
	}
	parent, err := openDirectory(state)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err := parent.root.Mkdir(set, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := parent.dir.Sync(); err != nil {
		return err
	}
	catalog, err := openTapeCatalog(state, set)
	if err != nil {
		return err
	}
	defer catalog.Close()
	raw, err := json.Marshal(tapeCatalogState{Version: 1, SetID: set, Volumes: []tapeVolumeState{}, Points: []tapePointRecord{}})
	if err != nil {
		return err
	}
	if err := publishMetadata(catalog.dir, tapeCatalogFile, raw); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		_, err = readTapeCatalog(catalog, set)
		return err
	}
	return nil
}

func readTapeCatalog(directory *Repository, set string) (tapeCatalogState, error) {
	var state tapeCatalogState
	raw, err := readMetadata(directory.root, tapeCatalogFile, tapeCatalogLimit)
	if err != nil {
		return state, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&state) != nil || decoder.Decode(new(any)) != io.EOF || !state.valid(set) {
		return tapeCatalogState{}, ErrTapeMedia
	}
	return state, nil
}

func (state tapeCatalogState) valid(set string) bool {
	if state.Version != 1 || !ValidID(set) || state.SetID != set || state.Volumes == nil || state.Points == nil ||
		len(state.Volumes) > tapeVolumeLimit || len(state.Points) > tapePointLimit {
		return false
	}
	var last uint32
	labels := make(map[string]bool, len(state.Volumes))
	volumes := make(map[string]bool, len(state.Volumes))
	opened := false
	for _, entry := range state.Volumes {
		if !entry.valid() || entry.SetID != state.SetID || entry.Sequence <= last || volumes[entry.ID] || labels[entry.Label] {
			return false
		}
		volumes[entry.ID], labels[entry.Label] = true, true
		last = entry.Sequence
		if !entry.Closed {
			if opened || entry.ID != state.ActiveVolume {
				return false
			}
			opened = true
		}
	}
	if opened != (state.ActiveVolume != "") {
		return false
	}
	pointIDs := make(map[string]bool, len(state.Points))
	files := make(map[string]uint32, len(state.Volumes))
	for _, point := range state.Points {
		if !point.valid() || point.SetID != state.SetID || !volumes[point.VolumeID] || pointIDs[point.PointID] ||
			point.File != files[point.VolumeID]+1 {
			return false
		}
		files[point.VolumeID], pointIDs[point.PointID] = point.File, true
	}
	return true
}

func saveTapeCatalog(directory *Repository, state tapeCatalogState) error {
	if !state.valid(state.SetID) {
		return ErrTapeMedia
	}
	raw, err := json.Marshal(state)
	if err != nil || len(raw) > tapeCatalogLimit {
		return errors.Join(ErrTapeMedia, err)
	}
	temp := ".catalog-" + rand.Text()
	defer directory.root.Remove(temp)
	if err := writeMetadata(directory.root, temp, raw); err != nil {
		return err
	}
	if err := directory.root.Rename(temp, tapeCatalogFile); err != nil {
		return err
	}
	return directory.dir.Sync()
}

func (state tapeCatalogState) volume(id string) int {
	return slices.IndexFunc(state.Volumes, func(volume tapeVolumeState) bool { return volume.ID == id })
}

func (state tapeCatalogState) point(id string) int {
	return slices.IndexFunc(state.Points, func(point tapePointRecord) bool { return point.PointID == id })
}

func (state tapeCatalogState) volumeUsage(id string) (nextFile uint32, usedBytes uint64) {
	nextFile, usedBytes = 1, tapeBlockSize
	for _, point := range state.Points {
		if point.VolumeID == id {
			nextFile++
			usedBytes += min(math.MaxUint64-usedBytes, point.occupiedBytes())
		}
	}
	return nextFile, usedBytes
}

func (state *tapeCatalogState) addVolume(volume TapeVolume, activate bool) error {
	if !volume.valid() || volume.SetID != state.SetID {
		return ErrTapeMedia
	}
	if existing := state.volume(volume.ID); existing >= 0 {
		if !sameTapeVolume(state.Volumes[existing].TapeVolume, volume) || (activate && state.ActiveVolume != volume.ID) {
			return ErrTapeCatalogChanged
		}
		return nil
	}
	if len(state.Volumes) >= tapeVolumeLimit || slices.ContainsFunc(state.Volumes, func(previous tapeVolumeState) bool {
		return previous.Label == volume.Label || previous.Sequence == volume.Sequence
	}) {
		return ErrTapeCatalogChanged
	}
	if activate {
		if previous := state.volume(state.ActiveVolume); previous >= 0 {
			state.Volumes[previous].Closed = true
		}
		state.ActiveVolume = volume.ID
	}
	state.Volumes = append(state.Volumes, tapeVolumeState{TapeVolume: volume, Closed: !activate})
	slices.SortFunc(state.Volumes, func(left, right tapeVolumeState) int { return int(left.Sequence) - int(right.Sequence) })
	return nil
}

func sameTapeVolume(left, right TapeVolume) bool {
	return left.SetID == right.SetID && left.ID == right.ID && left.Label == right.Label &&
		left.Sequence == right.Sequence && left.CreatedAt.Equal(right.CreatedAt) && left.Capacity == right.Capacity
}

func (state *tapeCatalogState) addPoint(point tapePointRecord) error {
	if !point.valid() || point.SetID != state.SetID || state.volume(point.VolumeID) < 0 {
		return ErrTapeMedia
	}
	if existing := state.point(point.PointID); existing >= 0 {
		previous := state.Points[existing]
		if previous.ManifestSHA256 != point.ManifestSHA256 || previous.ArchiveSHA256 != point.ArchiveSHA256 ||
			previous.Bytes != point.Bytes || previous.File != point.File || previous.VolumeID != point.VolumeID {
			return ErrTapeCatalogChanged
		}
		return nil
	}
	next, _ := state.volumeUsage(point.VolumeID)
	if point.File != next || len(state.Points) >= tapePointLimit {
		return ErrTapeCatalogChanged
	}
	state.Points = append(state.Points, point)
	return nil
}

func (directory *Repository) tapeCatalogLock(set string) (tapeCatalogState, error) {
	if err := tryBackupLock(directory.dir, unix.LOCK_EX); err != nil {
		return tapeCatalogState{}, err
	}
	return readTapeCatalog(directory, set)
}

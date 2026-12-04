package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var (
	changerDevice = regexp.MustCompile(`^sg[0-9]{1,6}$`)
	changerDrive  = regexp.MustCompile(`^[[:space:]]*Data Transfer Element[[:space:]]+([0-9]+):[[:space:]]*(Empty|Full)(.*)$`)
	changerSlot   = regexp.MustCompile(`^[[:space:]]*Storage Element[[:space:]]+([0-9]+)([[:space:]]+IMPORT/EXPORT)?:[[:space:]]*(Empty|Full)(.*)$`)
	changerLabel  = regexp.MustCompile(`VolumeTag[[:space:]]*=[[:space:]]*([A-Z0-9-]+)`)
	changerSource = regexp.MustCompile(`\(Storage Element[[:space:]]+([0-9]+)[[:space:]]+Loaded\)`)
)

type tapeChangerCartridge struct {
	label  string
	source uint32
	full   bool
}

type tapeChangerStatus struct {
	drives map[uint32]tapeChangerCartridge
	slots  map[uint32]tapeChangerCartridge
}

func ListTapeChangers() ([]TapeChanger, error) {
	result := make([]TapeChanger, 0)
	if tapeChangerExecutable() == "" {
		return result, nil
	}
	entries, err := os.ReadDir("/sys/class/scsi_generic")
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !changerDevice.MatchString(entry.Name()) {
			continue
		}
		sys := filepath.Join("/sys/class/scsi_generic", entry.Name(), "device")
		kind, err := os.ReadFile(filepath.Join(sys, "type"))
		if err != nil || strings.TrimSpace(string(kind)) != "8" {
			continue
		}
		device := filepath.Join("/dev", entry.Name())
		var stat unix.Stat_t
		if err := unix.Lstat(device, &stat); err != nil || !tapeChangerDevice(stat) {
			continue
		}
		identity, _ := os.ReadFile(filepath.Join(sys, "vpd_pg83"))
		if len(identity) <= 4 {
			path, err := filepath.EvalSymlinks(sys)
			if err != nil {
				continue
			}
			identity = []byte(path)
		}
		model, _ := os.ReadFile(filepath.Join(sys, "model"))
		id := sha256.Sum256(identity)
		result = append(result, TapeChanger{ID: hex.EncodeToString(id[:]), Path: device, Model: strings.TrimSpace(string(model))})
	}
	return result, nil
}

func tapeChangerDevice(stat unix.Stat_t) bool {
	return stat.Mode&unix.S_IFMT == unix.S_IFCHR && unix.Major(uint64(stat.Rdev)) == 21 && stat.Uid == 0
}

func tapeChangerPath(id string) (string, error) {
	if !digestPattern.MatchString(id) {
		return "", ErrTapeDriveUnavailable
	}
	devices, err := ListTapeChangers()
	if err != nil {
		return "", err
	}
	var path string
	for _, device := range devices {
		if device.ID == id {
			if path != "" {
				return "", ErrTapeDriveUnavailable
			}
			path = device.Path
		}
	}
	if path == "" {
		return "", ErrTapeDriveUnavailable
	}
	return path, nil
}

func openTapeChanger(id string) (*os.File, error) {
	path, err := tapeChangerPath(id)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	var opened unix.Stat_t
	if err := unix.Fstat(fd, &opened); err != nil || !tapeChangerDevice(opened) {
		file.Close()
		return nil, ErrTapeDriveUnavailable
	}
	if err := tryBackupLock(file, unix.LOCK_EX); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func tapeChangerExecutable() string {
	for _, path := range []string{"/usr/sbin/mtx", "/usr/bin/mtx"} {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return path
		}
	}
	return ""
}

func queryTapeChanger(ctx context.Context, path string, args ...string) ([]byte, error) {
	executable := tapeChangerExecutable()
	if executable == "" {
		return nil, ErrTapeDriveUnavailable
	}
	work, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(work, executable, append([]string{"-f", path}, args...)...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("tape changer %s: %w", args[0], err)
	}
	return output, nil
}

func parseTapeChanger(text []byte) (tapeChangerStatus, error) {
	result := tapeChangerStatus{drives: map[uint32]tapeChangerCartridge{}, slots: map[uint32]tapeChangerCartridge{}}
	for _, line := range strings.Split(string(text), "\n") {
		if match := changerDrive.FindStringSubmatch(line); len(match) > 0 {
			index, err := strconv.ParseUint(match[1], 10, 16)
			if err != nil || len(result.drives) >= 1024 {
				return tapeChangerStatus{}, ErrTapeMedia
			}
			drive := changerCartridge(match[2], match[3])
			if source := changerSource.FindStringSubmatch(match[3]); drive.full && len(source) > 0 {
				origin, err := strconv.ParseUint(source[1], 10, 16)
				if err != nil {
					return tapeChangerStatus{}, ErrTapeMedia
				}
				drive.source = uint32(origin)
			}
			if _, duplicate := result.drives[uint32(index)]; duplicate {
				return tapeChangerStatus{}, ErrTapeMedia
			}
			result.drives[uint32(index)] = drive
		}
		if match := changerSlot.FindStringSubmatch(line); len(match) > 0 && match[2] == "" {
			index, err := strconv.ParseUint(match[1], 10, 16)
			if err != nil || index == 0 || len(result.slots) >= 8192 {
				return tapeChangerStatus{}, ErrTapeMedia
			}
			if _, duplicate := result.slots[uint32(index)]; duplicate {
				return tapeChangerStatus{}, ErrTapeMedia
			}
			result.slots[uint32(index)] = changerCartridge(match[3], match[4])
		}
	}
	if len(result.drives) == 0 || len(result.slots) == 0 {
		return tapeChangerStatus{}, ErrTapeMedia
	}
	return result, nil
}

func changerCartridge(kind, info string) tapeChangerCartridge {
	cartridge := tapeChangerCartridge{full: kind == "Full"}
	if match := changerLabel.FindStringSubmatch(info); cartridge.full && len(match) > 0 && tapeVolumeLabel.MatchString(match[1]) {
		cartridge.label = match[1]
	}
	return cartridge
}

func changerInventory(ctx context.Context, path string) (tapeChangerStatus, error) {
	output, err := queryTapeChanger(ctx, path, "status")
	if err != nil {
		return tapeChangerStatus{}, err
	}
	return parseTapeChanger(output)
}

func (s tapeChangerStatus) source(label string) (uint32, bool) {
	var slot uint32
	for number, cartridge := range s.slots {
		if !cartridge.full || cartridge.label != label {
			continue
		}
		if slot != 0 {
			return 0, false
		}
		slot = number
	}
	return slot, slot != 0
}

func (s tapeChangerStatus) unload(index uint32, expected string) (uint32, error) {
	loaded, ok := s.drives[index]
	back, exists := s.slots[loaded.source]
	if !ok || !loaded.full || loaded.label != expected || loaded.source == 0 || !exists || back.full {
		return 0, ErrTapeVolumeNeeded
	}
	return loaded.source, nil
}

func runTapeChangerMotion(ctx context.Context, path, verb string, slot, drive uint32) error {
	_, err := queryTapeChanger(ctx, path, verb, strconv.FormatUint(uint64(slot), 10), strconv.FormatUint(uint64(drive), 10))
	return err
}

func (r *tapeRepository) matchChangerLabel(expected string) error {
	binding := r.profile.Changer
	library, err := openTapeChanger(binding.ID)
	if err != nil {
		return err
	}
	defer library.Close()
	state, err := changerInventory(r.ctx, library.Name())
	if err != nil {
		return err
	}
	current := state.drives[binding.DriveNumber]
	if !current.full || current.label != expected {
		return ErrTapeVolumeNeeded
	}
	return nil
}

func (r *tapeRepository) loadCartridge(catalog tapeCatalogState, id string) (TapeVolumeResult, error) {
	binding := r.profile.Changer
	index := catalog.volume(id)
	if binding == nil || index < 0 {
		return TapeVolumeResult{}, ErrTapeVolumeNeeded
	}
	volume := catalog.Volumes[index].TapeVolume
	library, err := openTapeChanger(binding.ID)
	if err != nil {
		return TapeVolumeResult{}, err
	}
	defer library.Close()
	state, err := changerInventory(r.ctx, library.Name())
	if err != nil {
		return TapeVolumeResult{}, err
	}
	current, ok := state.drives[binding.DriveNumber]
	if !ok {
		return TapeVolumeResult{}, ErrTapeDriveUnavailable
	}
	if !current.full || current.label != volume.Label {
		target, ok := state.source(volume.Label)
		if !ok {
			return TapeVolumeResult{}, ErrTapeVolumeNeeded
		}
		if current.full {
			if err := r.returnCartridge(library.Name(), state, catalog, current); err != nil {
				return TapeVolumeResult{}, err
			}
		}
		if err := runTapeChangerMotion(r.ctx, library.Name(), "load", target, binding.DriveNumber); err != nil {
			return TapeVolumeResult{}, err
		}
	}
	if err := r.confirmCartridge(volume); err != nil {
		return TapeVolumeResult{}, err
	}
	next, _ := catalog.volumeUsage(volume.ID)
	return TapeVolumeResult{Volume: volume, PointCount: next - 1}, nil
}

func (r *tapeRepository) returnCartridge(changer string, state tapeChangerStatus, catalog tapeCatalogState, current tapeChangerCartridge) error {
	binding := r.profile.Changer
	slot, err := state.unload(binding.DriveNumber, current.label)
	if err != nil || current.label == "" {
		return ErrTapeVolumeNeeded
	}
	for _, entry := range catalog.Volumes {
		if entry.Label != current.label {
			continue
		}
		drive, err := r.open(r.ctx, r.profile.DriveID, false)
		if err != nil {
			return err
		}
		defer drive.Close()
		if err := r.matchVolume(drive, entry.TapeVolume); err != nil {
			return err
		}
		return runTapeChangerMotion(r.ctx, changer, "unload", slot, binding.DriveNumber)
	}
	return ErrTapeVolumeNeeded
}

func (r *tapeRepository) unloadCartridge(volume TapeVolume) error {
	binding := r.profile.Changer
	library, err := openTapeChanger(binding.ID)
	if err != nil {
		return err
	}
	defer library.Close()
	state, err := changerInventory(r.ctx, library.Name())
	if err != nil {
		return err
	}
	slot, err := state.unload(binding.DriveNumber, volume.Label)
	if err != nil {
		return err
	}
	if err := runTapeChangerMotion(r.ctx, library.Name(), "unload", slot, binding.DriveNumber); err != nil {
		return err
	}
	state, err = changerInventory(r.ctx, library.Name())
	current, driveOK := state.drives[binding.DriveNumber]
	cartridge, slotOK := state.slots[slot]
	if err != nil || !driveOK || current.full || !slotOK || !cartridge.full || cartridge.label != volume.Label {
		return errors.Join(ErrTapeCatalogChanged, err)
	}
	return nil
}

func (r *tapeRepository) confirmCartridge(volume TapeVolume) error {
	work, cancel := context.WithTimeout(r.ctx, 35*time.Second)
	defer cancel()
	for {
		drive, err := r.open(work, r.profile.DriveID, false)
		if err == nil {
			defer drive.Close()
			return r.matchVolume(drive, volume)
		}
		if !errors.Is(err, ErrTapeVolumeNeeded) && !errors.Is(err, ErrBusy) && !errors.Is(err, unix.EBUSY) {
			return err
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-work.Done():
			timer.Stop()
			return errors.Join(ErrTapeVolumeNeeded, work.Err())
		case <-timer.C:
		}
	}
}

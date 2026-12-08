package network

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	GroupsDir          = "/etc/bbhyper/networks"
	MaxVLAN            = 4094
	Switch             = "bbhyper-sw0"
	MaxGuestEgressKBps = (1<<32 - 1) / 8
)

type PortGroup struct {
	VLAN            uint16 `json:"vlan"`
	Name            string `json:"name"`
	Generation      string `json:"generation,omitempty"`
	InternetSharing bool   `json:"internetSharing,omitempty"`
}

func (g PortGroup) Valid() bool {
	return g.VLAN > 0 && g.VLAN <= MaxVLAN && g.Name == strings.TrimSpace(g.Name) &&
		len(g.Name) > 0 && len(g.Name) <= 80 && utf8.ValidString(g.Name) && strings.IndexFunc(g.Name, unicode.IsControl) == -1 &&
		(g.Generation == "" || ValidRevision(g.Generation)) &&
		(!g.InternetSharing || g.VLAN > 1 && g.Name == InternetSharingName)
}

type GroupRecord struct {
	PortGroup
	Revision string `json:"revision"`
	Removed  bool   `json:"removed,omitempty"`
}

func ValidRevision(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func GroupRevision(identity string) string {
	digest := sha256.Sum256([]byte("bbhyper-port-group:" + identity))
	return hex.EncodeToString(digest[:])
}

func Group(dir string, vlan uint16) (PortGroup, error) {
	if vlan == 1 {
		return PortGroup{VLAN: 1, Name: "Local guest network", Generation: GroupRevision("builtin:1")}, nil
	}
	record, err := ReadGroupRecord(dir, vlan)
	if err != nil {
		return PortGroup{}, err
	}
	if record.Removed {
		return PortGroup{}, fs.ErrNotExist
	}
	return record.PortGroup, nil
}

var ErrGroupChanged = errors.New("the VM port group was replaced")

func CheckVMGroup(dir string, vlan uint16, generation string) error {
	group, err := Group(dir, vlan)
	if err != nil {
		return err
	}
	if generation != "" {
		if generation != group.Generation {
			return ErrGroupChanged
		}
		return nil
	}
	// Requests queued before generations were recorded cannot select a reused VLAN.
	_, err = os.Lstat(removedGroupPath(dir, vlan))
	if err == nil {
		return ErrGroupChanged
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func ReadGroupRecord(dir string, vlan uint16) (GroupRecord, error) {
	if vlan < 2 || vlan > MaxVLAN {
		return GroupRecord{}, errors.New("invalid configurable VLAN")
	}
	record, err := readGroupRecord(groupPath(dir, vlan), vlan, false)
	if errors.Is(err, fs.ErrNotExist) {
		return readGroupRecord(removedGroupPath(dir, vlan), vlan, true)
	}
	return record, err
}

func readGroupRecord(path string, vlan uint16, removed bool) (GroupRecord, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return GroupRecord{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1024 {
		return GroupRecord{}, errors.New("invalid port group file")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return GroupRecord{}, err
	}
	var record GroupRecord
	if err := json.Unmarshal(body, &record); err != nil || record.VLAN != vlan ||
		record.Removed != removed || !record.PortGroup.Valid() {
		return GroupRecord{}, errors.New("invalid port group configuration")
	}
	if record.Revision == "" && !record.Removed {
		record.Revision = GroupRevision("legacy:" + strconv.Itoa(int(vlan)) + ":" + record.Name + ":" +
			strconv.FormatInt(info.ModTime().UnixNano(), 10))
	}
	if !ValidRevision(record.Revision) {
		return GroupRecord{}, errors.New("invalid port group revision")
	}
	if record.Generation == "" {
		record.Generation = record.Revision
	}
	return record, nil
}

func Groups(dir string) ([]PortGroup, error) {
	first, _ := Group(dir, 1)
	groups := []PortGroup{first}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return groups, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		number, ok := strings.CutSuffix(entry.Name(), ".json")
		vlan, err := strconv.ParseUint(number, 10, 16)
		if !ok || err != nil || vlan < 2 || vlan > MaxVLAN || number != strconv.FormatUint(vlan, 10) {
			continue
		}
		group, err := Group(dir, uint16(vlan))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("load VLAN %d: %w", vlan, err)
		}
		groups = append(groups, group)
	}
	slices.SortFunc(groups, func(a, b PortGroup) int { return int(a.VLAN) - int(b.VLAN) })
	return groups, nil
}

func Define(dir string, group PortGroup) error {
	current, err := ReadGroupRecord(dir, group.VLAN)
	if err == nil && !current.Removed {
		return fs.ErrExist
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	revision := GroupRevision(rand.Text())
	group.Generation = revision
	return PublishGroupRecord(dir, GroupRecord{PortGroup: group, Revision: revision}, false)
}

// PublishGroupRecord atomically replaces an already validated revision under the group lock.
func PublishGroupRecord(dir string, record GroupRecord, replace bool) error {
	if !record.PortGroup.Valid() || record.VLAN == 1 || !ValidRevision(record.Revision) || !ValidRevision(record.Generation) {
		return errors.New("invalid port group configuration")
	}
	file, err := os.CreateTemp(dir, ".portgroup-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := file.Chmod(0644); err != nil {
		return err
	}
	if err := json.NewEncoder(file).Encode(record); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	publish := os.Link
	destination := groupPath(dir, record.VLAN)
	if record.Removed {
		destination = removedGroupPath(dir, record.VLAN)
	}
	if replace || record.Removed {
		publish = os.Rename
	}
	if err := publish(file.Name(), destination); err != nil {
		return err
	}
	if record.Removed {
		// Commit the removal receipt before unpublishing the active definition.
		if err := SyncGroups(dir); err != nil {
			return err
		}
		if err := os.Remove(groupPath(dir, record.VLAN)); err != nil {
			return err
		}
	}
	return SyncGroups(dir)
}

func SyncGroups(dir string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	folder, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer folder.Close()
	return folder.Sync()
}

func groupPath(dir string, vlan uint16) string {
	return filepath.Join(dir, strconv.Itoa(int(vlan))+".json")
}

func removedGroupPath(dir string, vlan uint16) string {
	return filepath.Join(dir, "."+strconv.Itoa(int(vlan))+".removed")
}

func TapName(id string) string {
	digest := sha256.Sum256([]byte("bbhyper-tap:" + id))
	return fmt.Sprintf("bbv%x", digest[:6])
}

func MAC(id string) string {
	digest := sha256.Sum256([]byte("bbhyper-mac:" + id))
	return (net.HardwareAddr{0x02, digest[0], digest[1], digest[2], digest[3], digest[4]}).String()
}

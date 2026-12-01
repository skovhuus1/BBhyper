package network

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

const (
	GroupsDir = "/etc/bbhyper/networks"
	MaxVLAN   = 4094
	Switch    = "bbhyper-sw0"
)

type PortGroup struct {
	VLAN uint16 `json:"vlan"`
	Name string `json:"name"`
}

func (g PortGroup) Valid() bool {
	return g.VLAN > 0 && g.VLAN <= MaxVLAN && g.Name == strings.TrimSpace(g.Name) &&
		len(g.Name) > 0 && len(g.Name) <= 80 && strings.IndexFunc(g.Name, unicode.IsControl) == -1
}

func Group(dir string, vlan uint16) (PortGroup, error) {
	if vlan == 1 {
		return PortGroup{VLAN: 1, Name: "Local guest network"}, nil
	}
	if vlan == 0 || vlan > MaxVLAN {
		return PortGroup{}, errors.New("invalid VM network VLAN")
	}
	path := groupPath(dir, vlan)
	info, err := os.Lstat(path)
	if err != nil {
		return PortGroup{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1024 {
		return PortGroup{}, errors.New("invalid port group file")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return PortGroup{}, err
	}
	var group PortGroup
	if err := json.Unmarshal(body, &group); err != nil || group.VLAN != vlan || !group.Valid() {
		return PortGroup{}, errors.New("invalid port group configuration")
	}
	return group, nil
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
		if err != nil {
			return nil, fmt.Errorf("load VLAN %d: %w", vlan, err)
		}
		groups = append(groups, group)
	}
	slices.SortFunc(groups, func(a, b PortGroup) int { return int(a.VLAN) - int(b.VLAN) })
	return groups, nil
}

func Define(dir string, group PortGroup) error {
	if !group.Valid() {
		return errors.New("provide a valid VLAN and port group name")
	}
	if group.VLAN == 1 {
		return errors.New("VLAN 1 is reserved for the built-in local guest network")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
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
	if err := json.NewEncoder(file).Encode(group); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Link(file.Name(), groupPath(dir, group.VLAN))
}

func groupPath(dir string, vlan uint16) string {
	return filepath.Join(dir, strconv.Itoa(int(vlan))+".json")
}

func TapName(id string) string {
	digest := sha256.Sum256([]byte("bbhyper-tap:" + id))
	return fmt.Sprintf("bbv%x", digest[:6])
}

func MAC(id string) string {
	digest := sha256.Sum256([]byte("bbhyper-mac:" + id))
	return (net.HardwareAddr{0x02, digest[0], digest[1], digest[2], digest[3], digest[4]}).String()
}

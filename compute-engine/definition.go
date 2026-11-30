package compute

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

const (
	DefinitionsDir = "/etc/bbhyper/vms"
	MediaDir       = "/var/lib/bbhyper/content/iso"
	Version        = 1
)

type Definition struct {
	Version   int    `json:"version"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	VCPUs     uint   `json:"vcpus"`
	MemoryMiB uint64 `json:"memoryMiB"`
	DiskGiB   uint64 `json:"diskGiB"`
	ISO       string `json:"iso,omitempty"`
}

var (
	validID        = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	validMediaName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,250}\.[iI][sS][oO]$`)
)

func ValidID(id string) bool { return validID.MatchString(id) }

func ValidMediaName(name string) bool { return validMediaName.MatchString(name) }

func NewID() string {
	var id [16]byte
	_, _ = rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func (d Definition) Validate() error {
	if d.Version != Version || !ValidID(d.ID) {
		return errors.New("invalid VM identifier or definition version")
	}
	if strings.TrimSpace(d.Name) == "" || len(d.Name) > 160 || strings.IndexFunc(d.Name, unicode.IsControl) != -1 {
		return errors.New("invalid VM name")
	}
	if d.VCPUs == 0 || d.MemoryMiB == 0 || d.MemoryMiB > math.MaxInt64>>20 ||
		d.DiskGiB == 0 || d.DiskGiB > math.MaxInt64>>30 {
		return errors.New("invalid VM CPU, RAM or disk configuration")
	}
	if d.ISO != "" && !ValidMediaName(d.ISO) {
		return errors.New("use a filename from the BBHyper ISO directory")
	}
	return nil
}

func Save(dir string, d Definition) error {
	if err := d.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".vm-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := temp.Chmod(0644); err != nil {
		return err
	}
	if _, err := temp.Write(append(body, '\n')); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	// Link publishes the completed definition without replacing an existing entry.
	return os.Link(temp.Name(), filepath.Join(dir, d.ID+".json"))
}

func Load(dir, id string) (Definition, error) {
	if !ValidID(id) {
		return Definition{}, errors.New("invalid VM identifier")
	}
	path := filepath.Join(dir, id+".json")
	info, err := os.Lstat(path)
	if err != nil {
		return Definition{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > 8192 {
		return Definition{}, errors.New("invalid VM definition file")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return Definition{}, err
	}
	var d Definition
	if err := json.Unmarshal(body, &d); err != nil {
		return Definition{}, errors.New("unreadable VM definition")
	}
	if err := d.Validate(); err != nil {
		return Definition{}, err
	}
	if d.ID != id {
		return Definition{}, errors.New("VM definition does not match its filename")
	}
	return d, nil
}

func List(dir string) ([]Definition, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return []Definition{}, nil
	}
	if err != nil {
		return nil, err
	}
	definitions := make([]Definition, 0, len(entries))
	for _, entry := range entries {
		id := strings.TrimSuffix(entry.Name(), ".json")
		if !ValidID(id) || entry.Name() == id {
			continue
		}
		definition, err := Load(dir, id)
		if err != nil {
			return nil, fmt.Errorf("load VM %s: %w", id, err)
		}
		definitions = append(definitions, definition)
	}
	return definitions, nil
}

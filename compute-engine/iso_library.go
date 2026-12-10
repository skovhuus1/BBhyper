package compute

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"virtualization-platform/storage-engine"
)

const (
	ISOStoresFile = "/etc/bbhyper/iso-stores.json"
	isoPageSize   = 50
	maxISOStores  = 64
)

var (
	ErrISOSelection  = errors.New("invalid ISO library selection")
	ErrISOStore      = errors.New("the ISO store is unavailable")
	ErrISOFile       = errors.New("the ISO file is unavailable")
	ErrISORevision   = errors.New("the selected ISO has changed")
	ErrISOFileFormat = errors.New("the selected file has no ISO or UDF volume descriptor")
	ErrISOShare      = errors.New("the shared ISO store is unavailable on this host")
	ErrISOContent    = errors.New("the shared ISO has different content on the destination")
	validISOStore    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

type ExternalISO struct {
	Store    string `json:"store"`
	Path     string `json:"path"`
	Revision string `json:"revision"`
}

func (s ExternalISO) Valid() bool {
	return validISOStore.MatchString(s.Store) && validISORelativePath(s.Path) && isoExtension(s.Path) && ValidMediaDigest(s.Revision)
}

func (ref ExternalISO) Removable() bool {
	_, managed := managedISOStoreID(ref.Store)
	return (ref.Store == "library" || managed) && ValidMediaName(ref.Path) && ref.Valid()
}

// LocalStorageID identifies managed local media. Ordinary library files use
// the default storage and registered external shares have no local target.
func (ref ExternalISO) LocalStorageID() string {
	id, ok := managedISOStoreID(ref.Store)
	if !ok {
		return ""
	}
	return id
}

const managedISOStorePrefix = "local-iso-"

func managedISOStoreID(store string) (string, bool) {
	id, ok := strings.CutPrefix(store, managedISOStorePrefix)
	return id, ok && ValidID(id)
}

func mountedISOStore(id, name string) ISOStore {
	return ISOStore{ID: managedISOStorePrefix + id, Name: name, Directory: storage.ManagedISOStorePath(id)}
}

type ISOStore struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Directory string `json:"directory"`
	SharedID  string `json:"sharedId,omitempty"`
}

type ISOStoreStatus struct {
	ISOStore
	Available bool `json:"available"`
}

type ISOLibraryRequest struct {
	Store     string      `json:"store,omitempty"`
	Folder    string      `json:"folder,omitempty"`
	Filter    string      `json:"filter,omitempty"`
	After     string      `json:"after,omitempty"`
	FilePath  string      `json:"filePath,omitempty"`
	Reference ExternalISO `json:"reference,omitzero"`
}

func (r ISOLibraryRequest) Valid() bool {
	if r.Reference != (ExternalISO{}) {
		return r.Store == "" && r.Folder == "" && r.Filter == "" && r.After == "" &&
			r.FilePath == "" && r.Reference.Valid()
	}
	if r.FilePath != "" {
		return r.Store == "" && r.Folder == "" && r.Filter == "" && r.After == "" &&
			isoAbsolutePath(r.FilePath) && isoExtension(r.FilePath)
	}
	if r.Store == "" {
		return r.Folder == "" && r.Filter == "" && r.After == ""
	}
	return validISOStore.MatchString(r.Store) && (r.Folder == "" || validISORelativePath(r.Folder)) &&
		isoText(r.Filter, 255) && (r.After == "" || validISOComponent(r.After))
}

type ISOEntry struct {
	Name      string      `json:"name"`
	Path      string      `json:"path"`
	Directory bool        `json:"directory"`
	Bytes     int64       `json:"bytes,omitempty"`
	Modified  string      `json:"modified,omitempty"`
	ISO       ExternalISO `json:"iso,omitzero"`
}

type ISOLibraryResult struct {
	Stores  []ISOStoreStatus `json:"stores,omitempty"`
	Entries []ISOEntry       `json:"entries,omitempty"`
	Next    string           `json:"next,omitempty"`
	File    *ISOEntry        `json:"file,omitempty"`
}

func (r ISOLibraryResult) Valid(source ISOLibraryRequest) bool {
	switch {
	case source.Reference != (ExternalISO{}):
		return len(r.Stores) == 0 && len(r.Entries) == 0 && r.Next == "" && r.File != nil &&
			r.File.valid() && r.File.ISO == source.Reference
	case source.FilePath != "":
		return len(r.Stores) == 0 && len(r.Entries) == 0 && r.Next == "" && r.File != nil &&
			r.File.valid() && !r.File.Directory && strings.HasSuffix(source.FilePath, "/"+r.File.Path)
	case source.Store == "":
		if len(r.Entries) != 0 || r.File != nil || r.Next != "" || len(r.Stores) == 0 {
			return false
		}
		seen := make(map[string]bool, len(r.Stores))
		for _, store := range r.Stores {
			if seen[store.ID] || !store.valid() {
				return false
			}
			seen[store.ID] = true
		}
		return true
	default:
		if len(r.Stores) != 0 || r.File != nil || len(r.Entries) > isoPageSize {
			return false
		}
		previous := source.After
		for _, entry := range r.Entries {
			if !entry.valid() || entry.Name <= previous || path.Join(source.Folder, entry.Name) != entry.Path ||
				(!entry.Directory && entry.ISO.Store != source.Store) {
				return false
			}
			previous = entry.Name
		}
		return r.Next == "" || (len(r.Entries) == isoPageSize && r.Next == previous)
	}
}

func (entry ISOEntry) valid() bool {
	if !validISORelativePath(entry.Path) || path.Base(entry.Path) != entry.Name {
		return false
	}
	if entry.Directory {
		return entry.Bytes == 0 && entry.Modified == "" && entry.ISO == (ExternalISO{})
	}
	_, err := time.Parse(time.RFC3339Nano, entry.Modified)
	return entry.Bytes > 0 && err == nil &&
		entry.ISO.Valid() && entry.ISO.Path == entry.Path
}

func (s ISOStore) valid() bool {
	return validISOStore.MatchString(s.ID) && strings.TrimSpace(s.Name) != "" && isoText(s.Name, 120) &&
		isoAbsolutePath(s.Directory) && (s.SharedID == "" || ValidID(s.SharedID))
}

func readISOStores(config io.Reader) ([]ISOStore, error) {
	decoder := json.NewDecoder(io.LimitReader(config, 64*1024+1))
	decoder.DisallowUnknownFields()
	var configured []ISOStore
	if err := decoder.Decode(&configured); err != nil || configured == nil ||
		decoder.Decode(new(any)) != io.EOF || len(configured) > maxISOStores {
		return nil, ErrISOStore
	}
	stores := []ISOStore{{ID: "library", Name: "ISO library", Directory: MediaDir}}
	seen := map[string]bool{"library": true}
	shared := make(map[string]bool)
	for _, store := range configured {
		if !store.valid() || strings.HasPrefix(store.ID, managedISOStorePrefix) || seen[store.ID] || store.SharedID != "" && shared[store.SharedID] {
			return nil, ErrISOStore
		}
		stores = append(stores, store)
		seen[store.ID] = true
		if store.SharedID != "" {
			shared[store.SharedID] = true
		}
	}
	return stores, nil
}

func validISORelativePath(value string) bool {
	if value == "" || len(value) > 3072 {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if !validISOComponent(part) {
			return false
		}
	}
	return true
}

func validISOComponent(value string) bool {
	return value != "" && !strings.HasPrefix(value, ".") && !strings.ContainsAny(value, "/\\") && isoText(value, 255)
}

func isoAbsolutePath(value string) bool {
	return strings.HasPrefix(value, "/") && validISORelativePath(strings.TrimPrefix(value, "/"))
}

func isoText(value string, length int) bool {
	return len(value) <= length && utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) == -1
}

func isoExtension(name string) bool { return strings.EqualFold(path.Ext(name), ".iso") }

// ValidISOImage recognizes the volume descriptors of ISO 9660 and UDF media.
func ValidISOImage(file *os.File, size int64) bool {
	if size%2048 != 0 || size < 17*2048 {
		return false
	}
	for sector := int64(16); sector < 32 && sector*2048 < size; sector++ {
		var standard [5]byte
		if _, err := file.ReadAt(standard[:], sector*2048+1); err != nil {
			return false
		}
		switch string(standard[:]) {
		case "CD001", "NSR02", "NSR03":
			return true
		}
	}
	return false
}

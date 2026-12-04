package backup

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"filippo.io/age"
	"golang.org/x/sys/unix"
)

const offsiteKeyLimit = 16
const offlineRecipientComment = "# bbhyper-offline-recipient:"

type offsiteKeys struct {
	identities []age.Identity
	offline    *age.X25519Recipient
}

func (k offsiteKeys) recipients() []age.Recipient {
	active := k.identities[0].(*age.X25519Identity).Recipient()
	if k.offline == nil {
		return []age.Recipient{active}
	}
	return []age.Recipient{active, k.offline}
}

func readPrivateConfig(filename string, maxSize int64) ([]byte, error) {
	if !validConfigPath(filename) {
		return nil, ErrRepository
	}
	root, err := os.OpenRoot(filepath.Dir(filename))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readMetadata(root, filepath.Base(filename), maxSize)
}

func GenerateOffsiteRecoveryKey(filename string) (string, error) {
	if !validConfigPath(filename) {
		return "", ErrRepository
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(filepath.Dir(filename))
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := writeMetadata(root, filepath.Base(filename), []byte(identity.String()+"\n")); err != nil {
		return "", err
	}
	dir, err := root.Open(".")
	if err != nil {
		return "", err
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return "", err
	}
	return identity.Recipient().String(), nil
}

func readOffsiteKeys(filename string) (offsiteKeys, error) {
	secret, err := readPrivateConfig(filename, 24<<10)
	if err != nil {
		return offsiteKeys{}, fmt.Errorf("read backup recovery identity: %w", err)
	}
	return parseOffsiteKeys(secret)
}

func parseOffsiteKeys(secret []byte) (offsiteKeys, error) {
	identities, err := age.ParseIdentities(bytes.NewReader(secret))
	if err != nil || len(identities) == 0 || len(identities) > offsiteKeyLimit {
		return offsiteKeys{}, errors.New("provide a valid private age X25519 backup keyring")
	}
	seen := make(map[string]bool, len(identities))
	for _, entry := range identities {
		identity, ok := entry.(*age.X25519Identity)
		if !ok || seen[identity.Recipient().String()] {
			return offsiteKeys{}, errors.New("provide distinct age X25519 backup identities")
		}
		seen[identity.Recipient().String()] = true
	}
	keys := offsiteKeys{identities: identities}
	for line := range bytes.Lines(secret) {
		recipient, found := strings.CutPrefix(strings.TrimSpace(string(line)), offlineRecipientComment)
		if !found {
			continue
		}
		offline, err := age.ParseX25519Recipient(strings.TrimSpace(recipient))
		if err != nil || keys.offline != nil || seen[offline.String()] {
			return offsiteKeys{}, errors.New("provide one separate age X25519 offline recipient")
		}
		keys.offline = offline
	}
	return keys, nil
}

type OffsiteKeyStatus struct {
	ActiveRecipient  string `json:"activeRecipient"`
	OfflineRecipient string `json:"offlineRecipient,omitempty"`
}

// SetOffsiteRecoveryKeys activates the selected node key and preserves older node identities for reading.
// The offline key is supplied as a public age recipient and its identity stays outside the node.
func SetOffsiteRecoveryKeys(filename, activeFilename, offlineRecipient string) (OffsiteKeyStatus, error) {
	var status OffsiteKeyStatus
	if !validConfigPath(filename) || (activeFilename == "" && offlineRecipient == "") {
		return status, ErrRepository
	}
	root, err := os.OpenRoot(filepath.Dir(filename))
	if err != nil {
		return status, err
	}
	defer root.Close()
	dir, err := privateDirectory(root)
	if err != nil {
		return status, fmt.Errorf("open root-owned private backup key directory: %w", err)
	}
	defer dir.Close()
	if err := tryBackupLock(dir, unix.LOCK_EX); err != nil {
		return status, err
	}
	name := filepath.Base(filename)
	previous, err := readMetadata(root, name, 24<<10)
	if err != nil {
		return status, err
	}
	keys, err := parseOffsiteKeys(previous)
	if err != nil {
		return status, err
	}
	if activeFilename != "" {
		active, err := readOffsiteKeys(activeFilename)
		if err != nil {
			return status, err
		}
		if len(active.identities) != 1 || active.offline != nil {
			return status, errors.New("provide a private file with one new node identity")
		}
		selected := active.identities[0].(*age.X25519Identity)
		identities := []age.Identity{selected}
		for _, identity := range keys.identities {
			if identity.(*age.X25519Identity).String() != selected.String() {
				identities = append(identities, identity)
			}
		}
		keys.identities = identities
	}
	if offlineRecipient != "" {
		keys.offline, err = age.ParseX25519Recipient(offlineRecipient)
		if err != nil {
			return status, errors.New("provide an age X25519 offline public recipient")
		}
	}
	var encoded strings.Builder
	if keys.offline != nil {
		encoded.WriteString(offlineRecipientComment + " " + keys.offline.String() + "\n")
	}
	for _, identity := range keys.identities {
		encoded.WriteString(identity.(*age.X25519Identity).String() + "\n")
	}
	updated := []byte(encoded.String())
	if _, err := parseOffsiteKeys(updated); err != nil {
		return status, err
	}
	if !bytes.Equal(previous, updated) {
		pending := ".bbhyper-recovery-" + rand.Text()
		defer root.Remove(pending)
		if err := writeMetadata(root, pending, updated); err != nil {
			return status, err
		}
		if err := root.Rename(pending, name); err != nil {
			return status, err
		}
		if err := dir.Sync(); err != nil {
			return status, err
		}
	}
	status.ActiveRecipient = keys.identities[0].(*age.X25519Identity).Recipient().String()
	if keys.offline != nil {
		status.OfflineRecipient = keys.offline.String()
	}
	return status, nil
}

func validConfigPath(path string) bool {
	return len(path) <= 4096 && filepath.IsAbs(path) && filepath.Clean(path) == path &&
		strings.IndexFunc(path, unicode.IsControl) < 0
}

package compute

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	UbuntuCredentialsDir = "/etc/credstore"
	ubuntuCredential     = "bbhyper-ubuntu-autoinstall"
)

type UbuntuProfile struct {
	Network      *UbuntuNetwork `json:"network,omitempty"`
	Hostname     string         `json:"hostname"`
	Username     string         `json:"username"`
	PasswordHash string         `json:"passwordHash,omitempty"`
	SSHKeys      []string       `json:"sshKeys,omitempty"`
	Timezone     string         `json:"timezone,omitempty"`
}

type ubuntuCredentialData struct {
	Profile UbuntuProfile `json:"profile"`
	Proof   string        `json:"proof"`
}

var (
	ubuntuServerISO = regexp.MustCompile(`^ubuntu-24\.04(?:\.[0-9]+)?-live-server-amd64\.iso$`)
	guestHostname   = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	guestUsername   = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,30}$`)
	guestPassword   = regexp.MustCompile(`^\$6\$(?:rounds=[0-9]{4,8}\$)?[A-Za-z0-9./]{1,16}\$[A-Za-z0-9./]{86}$`)
	guestTimezone   = regexp.MustCompile(`^[A-Za-z0-9_+-]+(?:/[A-Za-z0-9_+-]+)*$`)
)

func (p UbuntuProfile) Normalize() (UbuntuProfile, error) {
	if !p.Network.valid() {
		return UbuntuProfile{}, errors.New("invalid static Ubuntu IPv4 configuration")
	}
	if !guestHostname.MatchString(p.Hostname) || !guestUsername.MatchString(p.Username) || p.Username == "root" {
		return UbuntuProfile{}, errors.New("invalid guest hostname or username")
	}
	if p.PasswordHash != "" && !guestPassword.MatchString(p.PasswordHash) {
		return UbuntuProfile{}, errors.New("use a SHA-512 crypt hash for the guest password")
	}
	if len(p.SSHKeys) > 8 || (p.PasswordHash == "" && len(p.SSHKeys) == 0) {
		return UbuntuProfile{}, errors.New("provide a guest password hash or up to eight SSH public keys")
	}
	if p.Timezone == "" {
		p.Timezone = "Etc/UTC"
	}
	if p.Timezone == "Local" || len(p.Timezone) > 80 || !guestTimezone.MatchString(p.Timezone) {
		return UbuntuProfile{}, errors.New("invalid guest time zone")
	}
	if _, err := time.LoadLocation(p.Timezone); err != nil {
		return UbuntuProfile{}, errors.New("invalid guest time zone")
	}
	keys := make([]string, 0, len(p.SSHKeys))
	for _, input := range p.SSHKeys {
		if len(input) > 1200 || strings.ContainsAny(input, "\r\n") {
			return UbuntuProfile{}, errors.New("invalid SSH public key")
		}
		key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(input))
		if err != nil || len(options) != 0 || len(bytes.TrimSpace(rest)) != 0 {
			return UbuntuProfile{}, errors.New("use an SSH public key without authorized_keys options")
		}
		normalized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
		if !slices.Contains(keys, normalized) {
			keys = append(keys, normalized)
		}
	}
	p.SSHKeys = keys
	return p, nil
}

func ReadUbuntuProfile(path string) (UbuntuProfile, error) {
	file, err := os.Open(path)
	if err != nil {
		return UbuntuProfile{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16*1024 || info.Mode().Perm()&0077 != 0 {
		return UbuntuProfile{}, errors.New("use a private regular Ubuntu profile file of at most 16 KiB")
	}
	decoder := json.NewDecoder(io.LimitReader(file, 16*1024))
	decoder.DisallowUnknownFields()
	var profile UbuntuProfile
	if decoder.Decode(&profile) != nil || decoder.Decode(new(any)) != io.EOF {
		return UbuntuProfile{}, errors.New("invalid Ubuntu profile JSON")
	}
	return profile.Normalize()
}

// SaveUbuntuProfile publishes a private per-VM systemd credential.
func SaveUbuntuProfile(directory, id string, profile UbuntuProfile) error {
	if !ValidID(id) {
		return errors.New("invalid VM identifier")
	}
	profile, err := profile.Normalize()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(directory, 0755); err != nil {
		return err
	}
	folder, err := os.Lstat(directory)
	if err != nil || !folder.IsDir() || folder.Mode().Perm()&0022 != 0 {
		return errors.New("unsafe Ubuntu credential directory")
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	credential := ubuntuCredentialData{Profile: profile, Proof: hex.EncodeToString(nonce)}
	path := ubuntuCredentialPath(directory, id)
	err = publishUbuntuCredential(directory, path, credential)
	if !errors.Is(err, os.ErrExist) {
		return err
	}
	existing, err := loadUbuntuCredential(path)
	if err != nil {
		return err
	}
	if existing.Profile.Hostname != profile.Hostname || existing.Profile.Username != profile.Username ||
		existing.Profile.Timezone != profile.Timezone || existing.Profile.PasswordHash != profile.PasswordHash ||
		!existing.Profile.Network.equal(profile.Network) || !slices.Equal(existing.Profile.SSHKeys, profile.SSHKeys) {
		return errors.New("the VM already has a different Ubuntu installation profile")
	}
	return nil
}

func ubuntuCredentialPath(directory, id string) string {
	return filepath.Join(directory, "bbhyper-ubuntu-"+id)
}

func publishUbuntuCredential(directory, path string, credential ubuntuCredentialData) error {
	temp, err := os.CreateTemp(directory, ".ubuntu-install-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := json.NewEncoder(temp).Encode(credential); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Link(temp.Name(), path)
}

func loadUbuntuCredential(path string) (ubuntuCredentialData, error) {
	return readUbuntuCredential(path, 0077)
}

func readUbuntuCredential(path string, forbidden os.FileMode) (ubuntuCredentialData, error) {
	var credential ubuntuCredentialData
	info, err := os.Lstat(path)
	if err != nil {
		return credential, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16*1024 || info.Mode().Perm()&forbidden != 0 {
		return credential, errors.New("invalid Ubuntu credential file")
	}
	file, err := os.Open(path)
	if err != nil {
		return credential, err
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, 16*1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&credential) != nil || decoder.Decode(new(any)) != io.EOF ||
		!ValidMediaDigest(credential.Proof) {
		return ubuntuCredentialData{}, errors.New("invalid Ubuntu installation credential")
	}
	credential.Profile, err = credential.Profile.Normalize()
	return credential, err
}

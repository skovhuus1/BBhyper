package updatecenter

import (
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"virtualization-platform/update-engine"
)

var (
	ErrUnavailable = errors.New("the update source is not configured")
	ErrBusy        = errors.New("an update check is already running")
)

type Status struct {
	Repository       string `json:"repository"`
	InstalledVersion string `json:"installedVersion"`
	Ready            bool   `json:"ready"`
	Issue            string `json:"issue,omitempty"`
}

type Service struct {
	status Status
	client *update.GitHub
	keys   []ed25519.PublicKey
	cache  string
	check  chan struct{}
}

func Load() *Service {
	repository := setting("BBHYPER_UPDATE_REPOSITORY", "skovhuus1/BBhyper")
	s := &Service{
		status: Status{Repository: repository},
		cache:  setting("BBHYPER_UPDATE_CACHE", "/var/lib/bbhyper/update-cache"),
		check:  make(chan struct{}, 1),
	}
	version, err := readSmall(setting("BBHYPER_UPDATE_VERSION_FILE", "/etc/bbhyper/version"))
	installed, ok := strings.CutPrefix(strings.TrimSpace(string(version)), "BBHyper ")
	if err != nil || !ok || !update.ValidVersion(installed) {
		s.status.Issue = "update_version_unavailable"
		return s
	}
	s.status.InstalledVersion = installed
	keys, err := loadKeys(setting("BBHYPER_UPDATE_TRUST_DIR", "/etc/bbhyper/update-keys"))
	if err != nil || len(keys) == 0 {
		s.status.Issue = "update_trust_unavailable"
		return s
	}
	token := ""
	if path := os.Getenv("BBHYPER_UPDATE_TOKEN_FILE"); path != "" {
		data, err := readSmall(path)
		token = strings.TrimSpace(string(data))
		clear(data)
		if err != nil || token == "" {
			s.status.Issue = "update_credentials_unavailable"
			return s
		}
	}
	client, err := update.NewGitHub(repository, token)
	if err != nil {
		s.status.Issue = "update_source_invalid"
		return s
	}
	s.client, s.keys = client, keys
	s.status.Ready = true
	return s
}

func (s *Service) Status() Status {
	if s == nil {
		return Status{Issue: "updates_unavailable"}
	}
	return s.status
}

func (s *Service) Check(ctx context.Context, channel string) (*update.GitHubUpdate, error) {
	if !s.Status().Ready {
		return nil, ErrUnavailable
	}
	select {
	case s.check <- struct{}{}:
		defer func() { <-s.check }()
	default:
		return nil, ErrBusy
	}
	return s.client.Check(ctx, update.Policy{InstalledVersion: s.status.InstalledVersion, Channel: channel}, s.keys)
}

func (s *Service) Download(ctx context.Context, channel, manifestID string) (*update.StagedUpdate, error) {
	if !s.Status().Ready {
		return nil, ErrUnavailable
	}
	return s.client.Fetch(ctx, s.cache, update.Policy{InstalledVersion: s.status.InstalledVersion, Channel: channel}, s.keys, manifestID)
}

func setting(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func loadKeys(directory string) ([]ed25519.PublicKey, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	keys := make([]ed25519.PublicKey, 0)
	for _, entry := range entries {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".pem" {
			continue
		}
		data, err := readSmall(filepath.Join(directory, entry.Name()))
		if err != nil {
			return nil, err
		}
		key, err := update.ParsePublicKey(data)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, nil
}

func readSmall(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	const limit = 16 * 1024
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err == nil && (len(data) == 0 || len(data) > limit) {
		err = errors.New("invalid update configuration file size")
	}
	return data, err
}

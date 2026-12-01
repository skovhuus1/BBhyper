package update

import (
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"os"
	"runtime"
)

const bootstrapCachePath = "var/lib/bbhyper/bootstrap-cache"
const BootstrapCache = "/" + bootstrapCachePath

const MaxBootstrapKeys = 32

type BootstrapResponse struct {
	State   string        `json:"state"`
	Release *StagedUpdate `json:"release,omitempty"`
}

// NodeBootstrapCache checks a fresh Debian host and opens the private bootstrap
// area for the SSH receiver. The normal update cache has a different purpose.
func NodeBootstrapCache() (string, error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return "", errors.New("the bootstrap receiver requires Linux and root")
	}
	system, err := os.OpenRoot("/")
	if err != nil {
		return "", err
	}
	defer system.Close()
	if err := requireNodePlatform(system, "amd64", "trixie"); err != nil {
		return "", err
	}
	for _, path := range []string{versionPath, "etc/bbhyper-agent/agent-id"} {
		if _, err := system.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("the system already has a BBHyper installation")
		}
	}
	for _, path := range []string{"var", "var/lib", "var/lib/bbhyper", "var/lib/bbhyper/bootstrap-cache"} {
		if path == "var/lib/bbhyper" || path == "var/lib/bbhyper/bootstrap-cache" {
			if err := system.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
		}
		info, err := system.Lstat(path)
		if err != nil {
			return "", err
		}
		uid, _ := nodeOwner(info)
		if !info.IsDir() || uid != 0 || info.Mode().Perm()&0022 != 0 ||
			(path == "var/lib/bbhyper/bootstrap-cache" && info.Mode().Perm() != 0700) {
			return "", errors.New("the bootstrap cache is outside a root-owned private directory")
		}
	}
	return BootstrapCache, nil
}

func bootstrapPolicy(channel string, manifest Manifest) error {
	if !ValidChannel(channel) || manifest.Channel != channel || manifest.Architecture != runtime.GOARCH {
		return ErrDeliveryRejected
	}
	return nil
}

func CachedBootstrapStatus(ctx context.Context, directory, id, channel string, keys []ed25519.PublicKey) (StagedUpdate, error) {
	return cachedDeliveryStatus(ctx, directory, id, keys, func(manifest Manifest) error { return bootstrapPolicy(channel, manifest) })
}

func ReceiveBootstrap(ctx context.Context, source io.Reader, length int64, directory, id, channel string, keys []ed25519.PublicKey) (StagedUpdate, error) {
	return receiveDelivery(ctx, source, length, directory, id, keys, func(manifest Manifest) error { return bootstrapPolicy(channel, manifest) })
}

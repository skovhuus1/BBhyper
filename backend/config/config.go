package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
)

type Settings struct {
	Bind           string
	PublicOrigin   string
	SecureCookies  bool
	PostgresDSN    string
	RedisURL       string
	MasterKey      []byte
	BootstrapToken string
}

func Load() (Settings, error) {
	bind := os.Getenv("BBHYPER_BIND")
	if bind == "" {
		bind = "127.0.0.1:8080"
	}
	if _, _, err := net.SplitHostPort(bind); err != nil {
		return Settings{}, errors.New("BBHYPER_BIND must be a host and port")
	}
	origin, secure, err := validateOrigin(os.Getenv("BBHYPER_PUBLIC_ORIGIN"), os.Getenv("BBHYPER_ALLOW_LOOPBACK_HTTP") == "1")
	if err != nil {
		return Settings{}, err
	}
	dsn, err := readSecret("BBHYPER_POSTGRES_DSN", true)
	if err != nil {
		return Settings{}, err
	}
	redisURL, err := readSecret("BBHYPER_REDIS_URL", true)
	if err != nil {
		return Settings{}, err
	}
	masterKeyText, err := readSecret("BBHYPER_MASTER_KEY", true)
	if err != nil {
		return Settings{}, err
	}
	masterKey, err := base64.StdEncoding.DecodeString(masterKeyText)
	if err != nil || len(masterKey) != 32 {
		return Settings{}, errors.New("BBHYPER_MASTER_KEY must be 32 bytes encoded as base64")
	}
	bootstrapToken, err := readSecret("BBHYPER_BOOTSTRAP_TOKEN", false)
	if err != nil {
		return Settings{}, err
	}
	return Settings{
		Bind: bind, PublicOrigin: origin, SecureCookies: secure, PostgresDSN: dsn,
		RedisURL: redisURL, MasterKey: masterKey, BootstrapToken: bootstrapToken,
	}, nil
}

func validateOrigin(value string, allowLoopback bool) (string, bool, error) {
	origin, err := url.Parse(strings.TrimSpace(value))
	if err != nil || origin.Hostname() == "" || origin.User != nil || origin.RawQuery != "" ||
		origin.ForceQuery || origin.Fragment != "" || origin.Opaque != "" || origin.RawPath != "" ||
		(origin.Path != "" && origin.Path != "/") {
		return "", false, errors.New("BBHYPER_PUBLIC_ORIGIN must be an origin such as https://localhost:8443")
	}
	if origin.Scheme == "https" {
		return origin.Scheme + "://" + origin.Host, true, nil
	}
	host := origin.Hostname()
	ip := net.ParseIP(host)
	if origin.Scheme == "http" && allowLoopback && (host == "localhost" || (ip != nil && ip.IsLoopback())) {
		return origin.Scheme + "://" + origin.Host, false, nil
	}
	return "", false, errors.New("BBHYPER_PUBLIC_ORIGIN requires HTTPS")
}

func readSecret(name string, required bool) (string, error) {
	value := strings.TrimSpace(os.Getenv(name))
	path := strings.TrimSpace(os.Getenv(name + "_FILE"))
	if path != "" && value != "" {
		return "", fmt.Errorf("set either %s or %s_FILE", name, name)
	}
	if path != "" {
		file, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("cannot read %s_FILE", name)
		}
		value = strings.TrimSpace(string(file))
	}
	if required && value == "" {
		return "", fmt.Errorf("%s_FILE or %s is required", name, name)
	}
	return value, nil
}

package config

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Settings struct {
	Bind             string
	PublicOrigin     string
	SecureCookies    bool
	PostgresDSN      string
	RedisURL         string
	MasterKey        []byte
	BootstrapToken   string
	InstallerAccount string
	AgentIdentity    *tls.Certificate
	LocalAgent       *LocalAgent
	MigrationQuorum  *MigrationQuorum
	MetricsRetention time.Duration
}

type LocalAgent struct {
	Token       string
	Certificate string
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
	installerAccount, err := readSecret("BBHYPER_INSTALLER_ACCOUNT", false)
	if err != nil {
		return Settings{}, err
	}
	identity, localAgent, err := agentSettings()
	if err != nil {
		return Settings{}, err
	}
	migrationQuorum, err := migrationQuorumSettings()
	if err != nil {
		return Settings{}, err
	}
	if migrationQuorum != nil && identity == nil {
		return Settings{}, errors.New("live migration quorum requires the management agent TLS identity")
	}
	retention, err := metricsRetention(os.Getenv("BBHYPER_METRICS_RETENTION_DAYS"))
	if err != nil {
		return Settings{}, err
	}
	return Settings{
		Bind: bind, PublicOrigin: origin, SecureCookies: secure, PostgresDSN: dsn,
		RedisURL: redisURL, MasterKey: masterKey, BootstrapToken: bootstrapToken, AgentIdentity: identity, LocalAgent: localAgent,
		InstallerAccount: installerAccount, MetricsRetention: retention, MigrationQuorum: migrationQuorum,
	}, nil
}

func metricsRetention(setting string) (time.Duration, error) {
	if strings.TrimSpace(setting) == "" {
		return 30 * 24 * time.Hour, nil
	}
	days, err := strconv.Atoi(strings.TrimSpace(setting))
	if err != nil || days < 1 || days > 90 {
		return 0, errors.New("BBHYPER_METRICS_RETENTION_DAYS must be between 1 and 90")
	}
	return time.Duration(days) * 24 * time.Hour, nil
}

func agentSettings() (*tls.Certificate, *LocalAgent, error) {
	cert, err := readSecret("BBHYPER_AGENT_CLIENT_CERT", false)
	if err != nil {
		return nil, nil, err
	}
	key, err := readSecret("BBHYPER_AGENT_CLIENT_KEY", false)
	if err != nil {
		return nil, nil, err
	}
	var identity *tls.Certificate
	if cert != "" || key != "" {
		loaded, err := tls.X509KeyPair([]byte(cert), []byte(key))
		if err != nil {
			return nil, nil, errors.New("cannot load node controller TLS identity")
		}
		identity = &loaded
	}
	token, err := readSecret("BBHYPER_LOCAL_AGENT_TOKEN", false)
	if err != nil {
		return nil, nil, err
	}
	trust, err := readSecret("BBHYPER_LOCAL_AGENT_CERT", false)
	if err != nil {
		return nil, nil, err
	}
	if token == "" && trust == "" {
		return identity, nil, nil
	}
	if token == "" || trust == "" || identity == nil {
		return nil, nil, errors.New("local node enrollment requires a token, TLS trust and controller identity")
	}
	return identity, &LocalAgent{Token: token, Certificate: trust}, nil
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

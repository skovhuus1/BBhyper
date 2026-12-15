package update

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/container-engine"
)

const remoteAgentUnit = "bbh-remote-agent.service"
const remoteAgentConfig = "etc/bbhyper-agent"
const localAgentUnitPath = "etc/systemd/system/bbh-agent.service"
const agentWatchdogSettings = "Type=notify\nNotifyAccess=main\nWatchdogSec=30s\nWatchdogSignal=SIGKILL\nTimeoutStartSec=45s\n"
const remoteAgentUnitBody = `[Unit]
Description=BBHyper managed node agent
AssertPathExists=/etc/bbhyper/version
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
EnvironmentFile=/etc/bbhyper-agent/node.env
ExecStart=/usr/lib/bbhyper/bbhyper-agent --listen ${BBHYPER_NODE_LISTEN}
Restart=on-failure
UMask=0077
StateDirectory=bbhyper/node-updates bbhyper/update-transactions
StateDirectoryMode=0700
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=/etc/bbhyper/vms /etc/bbhyper/networks /var/lib/bbhyper/content/iso /etc/credstore -/run/lxc/lock -/var/lib/bbhyper/lxc-jobs
ProtectHome=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
PrivateTmp=yes
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK AF_PACKET

[Install]
WantedBy=multi-user.target
`

type remoteAgentIdentity struct {
	AgentID    string `json:"agentId"`
	ManifestID string `json:"manifestId"`
	Channel    string `json:"channel"`
	Address    string `json:"address"`
	Controller string `json:"controllerFingerprint"`
}

// ActivateBootstrapAgent checks the staged release, prepares the native node
// runtime, and starts the mTLS listener. Retries reuse the original credentials.
func ActivateBootstrapAgent(ctx context.Context, manifestID, channel, id, address string, controller []byte, keys []ed25519.PublicKey, reboot BootstrapReboot) (BootstrapAgentReceipt, error) {
	ip, err := netip.ParseAddr(address)
	if os.Geteuid() != 0 || !bootstrapAgentID.MatchString(id) || err != nil || ip.Zone() != "" ||
		!ip.IsGlobalUnicast() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return BootstrapAgentReceipt{}, errors.New("agent activation requires root, a node ID and a management IP")
	}
	ip = ip.Unmap()
	if err := requireAssignedAddress(ip); err != nil {
		return BootstrapAgentReceipt{}, err
	}
	certificate, err := parseControllerCertificate(controller)
	if err != nil {
		return BootstrapAgentReceipt{}, err
	}
	digest := sha256.Sum256(certificate.Raw)
	identity := remoteAgentIdentity{AgentID: id, ManifestID: manifestID, Channel: channel, Address: ip.String(), Controller: hex.EncodeToString(digest[:])}
	if err := checkNodePackages(ctx); err != nil {
		return BootstrapAgentReceipt{}, err
	}
	system, err := os.OpenRoot("/")
	if err != nil {
		return BootstrapAgentReceipt{}, err
	}
	defer system.Close()
	bootEntry, err := prepareBootstrapReboot(ctx, system, reboot)
	if err != nil {
		return BootstrapAgentReceipt{}, err
	}
	if err := checkExistingRemoteIdentity(system, identity); err != nil {
		return BootstrapAgentReceipt{}, err
	}
	application, err := InstallBootstrapApplication(ctx, system, manifestID, channel, keys)
	if err != nil {
		return BootstrapAgentReceipt{}, err
	}
	lock, err := lockNodeRoot(system, false)
	if err != nil {
		return BootstrapAgentReceipt{}, err
	}
	defer lock.Close()
	if err := prepareRemoteRuntime(ctx, system, id, keys); err != nil {
		return BootstrapAgentReceipt{}, err
	}
	listener := net.JoinHostPort(ip.String(), "9450")
	token, cert, err := openRemoteIdentity(system, identity, ip, listener, controller)
	if err != nil {
		return BootstrapAgentReceipt{}, err
	}
	unit := "etc/systemd/system/" + remoteAgentUnit
	if err := validateNodeParent(system, unit, false, false); err != nil {
		return BootstrapAgentReceipt{}, err
	}
	expectedUnit := bootstrapConstantState(remoteAgentUnitBody, 0644)
	current, err := inspectInstalledFile(ctx, system, unit, nil, expectedUnit.Size)
	if err != nil || (current != nil && !sameNodeFile(current, &expectedUnit)) {
		return BootstrapAgentReceipt{}, errors.New("an existing managed node unit conflicts with activation")
	}
	if current == nil {
		if err := writeBootstrapConstant(system, unit, remoteAgentUnitBody, 0644, id); err != nil {
			return BootstrapAgentReceipt{}, err
		}
	}
	if err := installRemoteAgentDropIns(ctx, system, id, application.agentUnitSHA256); err != nil {
		return BootstrapAgentReceipt{}, err
	}
	if err := runActivationCommand(ctx, "/usr/bin/systemctl", "daemon-reload"); err != nil {
		return BootstrapAgentReceipt{}, err
	}
	if bootEntry != "" {
		if err := runActivationCommand(ctx, "/usr/bin/systemctl", "enable", remoteAgentUnit); err != nil {
			return BootstrapAgentReceipt{}, err
		}
	} else {
		if err := runActivationCommand(ctx, "/usr/bin/systemctl", "enable", "--now", remoteAgentUnit); err != nil {
			return BootstrapAgentReceipt{}, err
		}
		if err := runActivationCommand(ctx, "/usr/bin/systemctl", "is-active", "--quiet", remoteAgentUnit); err != nil {
			return BootstrapAgentReceipt{}, err
		}
	}
	return BootstrapAgentReceipt{AgentID: id, ManifestID: manifestID, Version: application.Version,
		Endpoint: "https://" + listener, Token: token, Certificate: cert, Kernel: reboot.Kernel, Reboot: bootEntry != ""}, nil
}

// Derive remote agent settings from the approved appliance unit so installed
// managed node units retain their original identity.
func installRemoteAgentDropIns(ctx context.Context, system *os.Root, id, approvedUnit string) error {
	if approvedUnit == "" {
		return nil
	}
	unit, err := readMetadata(system, localAgentUnitPath, 32<<10)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(unit)
	if hex.EncodeToString(digest[:]) != approvedUnit {
		return errors.New("the local agent unit no longer matches the approved release")
	}
	if bytes.Contains(unit, []byte("\n"+agentWatchdogSettings)) {
		if err := installRemoteAgentDropIn(ctx, system, id, "10-bbhyper-watchdog.conf", "[Service]\n"+agentWatchdogSettings); err != nil {
			return err
		}
	}
	backupState, replicaMount := false, false
	for line := range strings.SplitSeq(string(unit), "\n") {
		directive, value, _ := strings.Cut(line, "=")
		switch directive {
		case "StateDirectory":
			backupState = backupState || slices.Contains(strings.Fields(value), "bbhyper/backup-node")
		case "ReadWritePaths":
			replicaMount = replicaMount || slices.Contains(strings.Fields(value), "-/mnt/bbhyper-backup-volumes")
		}
	}
	if backupState && replicaMount {
		return installRemoteAgentDropIn(ctx, system, id, "20-bbhyper-replica-peer.conf",
			"[Service]\nStateDirectory=bbhyper/backup-node\nReadWritePaths=-/mnt/bbhyper-backup-volumes\n")
	}
	return nil
}

func installRemoteAgentDropIn(ctx context.Context, system *os.Root, id, name, body string) error {
	path := "etc/systemd/system/" + remoteAgentUnit + ".d/" + name
	if err := validateNodeParent(system, path, true, false); err != nil {
		return err
	}
	want := bootstrapConstantState(body, 0644)
	current, err := inspectInstalledFile(ctx, system, path, nil, want.Size)
	if err != nil || (current != nil && !sameNodeFile(current, &want)) {
		return fmt.Errorf("remote agent configuration %s conflicts with activation", name)
	}
	if current == nil {
		return writeBootstrapConstant(system, path, body, 0644, id)
	}
	return nil
}

func requireAssignedAddress(wanted netip.Addr) error {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return err
	}
	for _, candidate := range addresses {
		prefix, err := netip.ParsePrefix(candidate.String())
		if err == nil && prefix.Addr().Unmap() == wanted {
			return nil
		}
	}
	return errors.New("the management IP is not assigned to this node")
}

func parseControllerCertificate(data []byte) (*x509.Certificate, error) {
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("provide exactly one management client certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	trust := x509.NewCertPool()
	trust.AddCert(cert)
	if _, err := cert.Verify(x509.VerifyOptions{Roots: trust, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		return nil, errors.New("management certificate is incompatible with TLS client authentication")
	}
	return cert, nil
}

func checkNodePackages(ctx context.Context) error {
	packages := []string{"systemd-sysv", "qemu-system-x86", "qemu-utils", "lxc", "openvswitch-switch", "slirp4netns", DebianKernelPackage}
	output, err := exec.CommandContext(ctx, "/usr/bin/dpkg-query", append([]string{"-W", "-f=${db:Status-Abbrev}\n"}, packages...)...).Output()
	if err != nil || strings.Count(string(output), "ii \n") != len(packages) {
		return errors.New("install the node's Debian dependency profile before activation")
	}
	return nil
}

func prepareRemoteRuntime(ctx context.Context, system *os.Root, id string, keys []ed25519.PublicKey) error {
	for _, dir := range []string{"etc/bbhyper/vms", "etc/bbhyper/networks", "etc/bbhyper/update-keys", "var/lib/bbhyper/content/iso", "etc/credstore", "run/lxc/lock"} {
		if err := validateNodeParent(system, dir+"/.checked", true, false); err != nil {
			return err
		}
	}
	const importTmpfiles = "etc/tmpfiles.d/bbhyper-disk-import.conf"
	if _, err := system.Lstat(importTmpfiles); err == nil {
		if err := runActivationCommand(ctx, "/usr/bin/systemd-tmpfiles", "--create", "/"+importTmpfiles); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, key := range keys {
		der, err := x509.MarshalPKIXPublicKey(key)
		if err != nil {
			return err
		}
		anchor := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
		digest := sha256.Sum256(key)
		name := "etc/bbhyper/update-keys/bootstrap-" + hex.EncodeToString(digest[:]) + ".pem"
		expected := bootstrapConstantState(anchor, 0644)
		current, err := inspectInstalledFile(ctx, system, name, nil, expected.Size)
		if err != nil || (current != nil && !sameNodeFile(current, &expected)) {
			return errors.New("an existing release trust anchor conflicts with activation")
		}
		if current == nil {
			if err := writeBootstrapConstant(system, name, anchor, 0644, id); err != nil {
				return err
			}
		}
	}
	return container.Prepare(ctx)
}

func runActivationCommand(ctx context.Context, executable string, args ...string) error {
	command := exec.CommandContext(ctx, executable, args...)
	command.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %s: %w: %s", executable, strings.Join(args, " "), err, bytes.TrimSpace(output))
	}
	return nil
}

func checkExistingRemoteIdentity(system *os.Root, wanted remoteAgentIdentity) error {
	state, err := openPreparedNode(system, remoteAgentConfig)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer state.Close()
	data, err := readMetadata(state, "activation.json", 4096)
	var existing remoteAgentIdentity
	if err != nil || json.Unmarshal(data, &existing) != nil || existing != wanted {
		return errors.New("the node has a different or unmanaged BBHyper agent identity")
	}
	return nil
}

func openRemoteIdentity(system *os.Root, wanted remoteAgentIdentity, ip netip.Addr, listener string, controller []byte) (string, string, error) {
	if err := checkExistingRemoteIdentity(system, wanted); err != nil {
		return "", "", err
	}
	if _, err := system.Lstat(remoteAgentConfig); errors.Is(err, os.ErrNotExist) {
		if err := createRemoteIdentity(system, wanted, ip, listener, controller); err != nil {
			return "", "", err
		}
	} else if err != nil {
		return "", "", err
	}
	state, err := openPreparedNode(system, remoteAgentConfig)
	if err != nil {
		return "", "", err
	}
	defer state.Close()
	return readRemoteIdentity(state, wanted, listener)
}

func createRemoteIdentity(system *os.Root, wanted remoteAgentIdentity, ip netip.Addr, listener string, controller []byte) error {
	if err := validateNodeParent(system, remoteAgentConfig, false, false); err != nil {
		return err
	}
	etc, err := system.OpenRoot("etc")
	if err != nil {
		return err
	}
	defer etc.Close()
	name := ".bbhyper-agent-" + rand.Text()
	if err := etc.Mkdir(name, 0700); err != nil {
		return err
	}
	defer etc.RemoveAll(name)
	state, err := etc.OpenRoot(name)
	if err != nil {
		return err
	}
	defer state.Close()
	cert, key, err := newAgentCertificate(wanted.AgentID, ip)
	if err != nil {
		return err
	}
	secret := make([]byte, 32)
	defer clear(secret)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	metadata, err := json.Marshal(wanted)
	if err != nil {
		return err
	}
	for file, data := range map[string][]byte{
		"agent-id": []byte(wanted.AgentID + "\n"), "token": []byte(base64.RawURLEncoding.EncodeToString(secret) + "\n"),
		"controller-ca.crt": controller, "tls.crt": cert, "tls.key": key, "activation.json": metadata,
		"node.env": []byte(remoteAgentEnvironment(listener, wanted.Channel)),
	} {
		if err := writeSyncedFile(state, file, bytes.NewReader(data)); err != nil {
			return err
		}
	}
	if err := syncDirectory(state); err != nil {
		return err
	}
	directory, err := etc.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	if err := unix.Renameat2(int(directory.Fd()), name, int(directory.Fd()), "bbhyper-agent", unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	return syncDirectory(etc)
}

func readRemoteIdentity(state *os.Root, wanted remoteAgentIdentity, listener string) (string, string, error) {
	for _, file := range []string{"agent-id", "token", "controller-ca.crt", "tls.crt", "tls.key", "activation.json", "node.env"} {
		info, err := state.Lstat(file)
		if err != nil {
			return "", "", err
		}
		uid, gid := nodeOwner(info)
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || uid != 0 || gid != 0 {
			return "", "", errors.New("agent identity is not private")
		}
	}
	id, idErr := readMetadata(state, "agent-id", 37)
	environment, envErr := readMetadata(state, "node.env", 256)
	trust, trustErr := readMetadata(state, "controller-ca.crt", 64<<10)
	certificate, certErr := readMetadata(state, "tls.crt", 64<<10)
	key, keyErr := readMetadata(state, "tls.key", 16<<10)
	token, tokenErr := readMetadata(state, "token", 44)
	if err := errors.Join(idErr, envErr, trustErr, certErr, keyErr, tokenErr); err != nil {
		return "", "", err
	}
	defer clear(key)
	defer clear(token)
	controller, err := parseControllerCertificate(trust)
	if err != nil {
		return "", "", err
	}
	digest := sha256.Sum256(controller.Raw)
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimSpace(string(token)))
	defer clear(decoded)
	if hex.EncodeToString(digest[:]) != wanted.Controller || string(id) != wanted.AgentID+"\n" ||
		string(environment) != remoteAgentEnvironment(listener, wanted.Channel) || err != nil || len(decoded) != 32 {
		return "", "", errors.New("persisted agent identity differs from activation")
	}
	pair, err := tls.X509KeyPair(certificate, key)
	if err != nil {
		return "", "", err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return "", "", err
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: wanted.Address}); err != nil {
		return "", "", err
	}
	return strings.TrimSpace(string(token)), string(certificate), nil
}

func remoteAgentEnvironment(listener, channel string) string {
	return "BBHYPER_NODE_LISTEN=" + listener + "\nBBHYPER_NODE_UPDATE_CHANNEL=" + channel + "\n"
}

func newAgentCertificate(id string, ip netip.Addr) ([]byte, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	cert := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: id},
		NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(2, 0, 0), IPAddresses: []net.IP{net.IP(ip.AsSlice())},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	encoded, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	defer clear(private)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: encoded}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}), nil
}

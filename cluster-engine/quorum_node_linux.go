//go:build linux

package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/host-os"
)

const (
	quorumConfigDir = "/etc/bbhyper/quorum"
	quorumService   = "bbh-quorum.service"
	quorumStateDir  = "/var/lib/bbhyper-quorum"
	quorumRunDir    = "/run/bbhyper-quorum"
	quorumLocalETCD = "/usr/lib/bbhyper/bbhyper-etcd"
)

type quorumNodePlan struct {
	Bundle     QuorumNodeBundle  `json:"bundle"`
	Peers      []QuorumPeer      `json:"peers"`
	KeyBinding *quorumKeyBinding `json:"keyBinding,omitempty"`
}

func ConfigureQuorumNode(ctx context.Context, nodeID string, bundle QuorumNodeBundle) error {
	return configureQuorumNode(ctx, nodeID, bundle, nil, nil)
}

func configureQuorumNode(ctx context.Context, nodeID string, bundle QuorumNodeBundle,
	ref *quorumKeyBinding,
	prepare func(context.Context, bool) ([]QuorumPeer, error),
) error {
	if os.Geteuid() != 0 {
		return ErrQuorumNodeConfiguration
	}
	if err := validateNodeBundle(bundle, nodeID); err != nil {
		return err
	}
	if _, err := installedQuorumRuntime(); err != nil {
		return err
	}
	parent, err := openEnrollmentParent(filepath.Dir(quorumConfigDir))
	if err != nil {
		return err
	}
	defer unix.Close(parent)
	if err := unix.Mkdirat(parent, filepath.Base(quorumConfigDir), 0700); err != nil && !errors.Is(err, unix.EEXIST) {
		return err
	}
	config, err := openOwnershipDirectory(quorumConfigDir)
	if err != nil {
		return err
	}
	defer unix.Close(config)
	lock, err := unix.Openat(config, ".configure.lock", unix.O_RDWR|unix.O_CREAT|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	defer unix.Close(lock)
	var info unix.Stat_t
	if err := unix.Fstat(lock, &info); err != nil || info.Uid != 0 || info.Mode != unix.S_IFREG|0600 {
		return ErrQuorumNodeConfiguration
	}
	if err := unix.Flock(lock, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	if err := installQuorumPlan(ctx, config, bundle, ref, prepare); err != nil {
		return err
	}
	units, err := openEnrollmentParent("/etc/systemd/system")
	if err != nil {
		return err
	}
	defer unix.Close(units)
	if err := publishQuorumFile(units, "/etc/systemd/system", quorumService, hostos.QuorumService, 0644); err != nil {
		return err
	}
	activate, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--now", "--no-block", quorumService}} {
		if output, err := exec.CommandContext(activate, "/usr/bin/systemctl", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("activate the BBHyper quorum member: %w: %s", err, output)
		}
	}
	return nil
}

func installQuorumPlan(ctx context.Context, config int, bundle QuorumNodeBundle,
	ref *quorumKeyBinding,
	prepare func(context.Context, bool) ([]QuorumPeer, error),
) error {
	data, err := readOwnershipFile(config, "member.json", MaxQuorumNodeBundle)
	if err == nil {
		defer clear(data)
		var current quorumNodePlan
		if decodeQuorumRecord(data, &current) != nil || !validQuorumPeers(current.Peers, bundle.NodeID, bundle.PeerURL) {
			return ErrQuorumNodeConfiguration
		}
		if ref != nil && (current.KeyBinding == nil || *current.KeyBinding != *ref) {
			return ErrQuorumNodeConfiguration
		}
		if err := compareQuorumBundle(current.Bundle, bundle); err != nil {
			return err
		}
		if prepare != nil {
			_, err = prepare(ctx, true)
		}
		return err
	}
	if !errors.Is(err, unix.ENOENT) {
		return err
	}
	peers := bundle.InitialPeers
	if prepare != nil {
		peers, err = prepare(ctx, false)
		if err != nil {
			return err
		}
	} else if bundle.State == QuorumJoin {
		connection, err := readHostOwnership("/etc/bbhyper/ownership", bundle.ClusterID)
		if err != nil {
			return err
		}
		peers, err = verifiedJoinPeers(ctx, connection, bundle, "", false)
		if err != nil {
			return err
		}
	}
	record, err := json.Marshal(quorumNodePlan{Bundle: bundle, Peers: peers, KeyBinding: ref})
	if err != nil || len(record) > MaxQuorumNodeBundle {
		return ErrQuorumNodeConfiguration
	}
	defer clear(record)
	return publishQuorumFile(config, quorumConfigDir, "member.json", record, 0600)
}

func compareQuorumBundle(existing, requested QuorumNodeBundle) error {
	old, err := json.Marshal(existing)
	if err != nil {
		return err
	}
	defer clear(old)
	current, err := json.Marshal(requested)
	if err != nil {
		return err
	}
	defer clear(current)
	if !bytes.Equal(old, current) {
		return fmt.Errorf("%w: quorum member already has a different configuration", ErrQuorumNodeConfiguration)
	}
	return nil
}

func verifiedJoinPeers(ctx context.Context, config OwnershipConnection, bundle QuorumNodeBundle,
	expectedMember string, configured bool,
) ([]QuorumPeer, error) {
	client, err := newQuorumClient(config)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	query := &MembershipController{client: client, clusterID: config.ClusterID}
	members, err := query.members(ctx)
	if err != nil {
		return nil, err
	}
	var peers []QuorumPeer
	for _, member := range members {
		name := member.Name
		if slices.Contains(member.PeerURLs, bundle.PeerURL) {
			if (!member.Learner && !configured) || len(member.PeerURLs) != 1 ||
				(name != "" && name != bundle.NodeID) || (expectedMember != "" && member.ID != expectedMember) {
				return nil, ErrQuorumNodeConfiguration
			}
			name = bundle.NodeID
		}
		for _, address := range member.PeerURLs {
			peers = append(peers, QuorumPeer{Name: name, URL: address})
		}
	}
	if !validQuorumPeers(peers, bundle.NodeID, bundle.PeerURL) {
		return nil, ErrQuorumNodeConfiguration
	}
	return peers, nil
}

func RunQuorumNode() error {
	if os.Geteuid() == 0 || os.Getenv("CREDENTIALS_DIRECTORY") != "/run/credentials/"+quorumService ||
		os.Getenv("RUNTIME_DIRECTORY") != quorumRunDir || os.Getenv("STATE_DIRECTORY") != quorumStateDir {
		return ErrQuorumNodeConfiguration
	}
	file, err := os.Open(filepath.Join(os.Getenv("CREDENTIALS_DIRECTORY"), "member.json"))
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxQuorumNodeBundle+1))
	_ = file.Close()
	if err != nil || len(data) > MaxQuorumNodeBundle {
		return ErrQuorumNodeConfiguration
	}
	defer clear(data)
	var plan quorumNodePlan
	if decodeQuorumRecord(data, &plan) != nil || validateNodeBundle(plan.Bundle, plan.Bundle.NodeID) != nil ||
		!validQuorumPeers(plan.Peers, plan.Bundle.NodeID, plan.Bundle.PeerURL) {
		return ErrQuorumNodeConfiguration
	}
	binary, err := installedQuorumRuntime()
	if err != nil {
		return err
	}
	args, err := launchQuorumArgs(plan, quorumRunDir, quorumStateDir)
	if err != nil {
		return err
	}
	env := slices.DeleteFunc(os.Environ(), func(item string) bool { return strings.HasPrefix(item, "ETCD_") })
	return unix.Exec(binary, append([]string{binary}, args...), env)
}

func launchQuorumArgs(plan quorumNodePlan, runtime, state string) ([]string, error) {
	files := map[string][]byte{
		"client-ca.pem": plan.Bundle.ClientTLS.CA, "client-cert.pem": plan.Bundle.ClientTLS.Certificate, "client-key.pem": plan.Bundle.ClientTLS.Key,
		"peer-ca.pem": plan.Bundle.PeerTLS.CA, "peer-cert.pem": plan.Bundle.PeerTLS.Certificate, "peer-key.pem": plan.Bundle.PeerTLS.Key,
	}
	for name, material := range files {
		out, err := os.OpenFile(filepath.Join(runtime, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0400)
		if err != nil {
			return nil, err
		}
		_, err = out.Write(material)
		if err := errors.Join(err, out.Close()); err != nil {
			return nil, err
		}
	}
	seeds := make([]string, 0, len(plan.Peers))
	for _, peer := range plan.Peers {
		seeds = append(seeds, peer.Name+"="+peer.URL)
	}
	bundle := plan.Bundle
	return []string{
		"--name", bundle.NodeID, "--data-dir", state,
		"--listen-client-urls", listenQuorumURL(bundle.BindAddress, bundle.ClientURL),
		"--advertise-client-urls", bundle.ClientURL,
		"--listen-peer-urls", listenQuorumURL(bundle.BindAddress, bundle.PeerURL),
		"--initial-advertise-peer-urls", bundle.PeerURL,
		"--initial-cluster", strings.Join(seeds, ","), "--initial-cluster-token", "bbhyper-" + bundle.ClusterID,
		"--initial-cluster-state", bundle.State, "--strict-reconfig-check=true",
		"--client-cert-auth", "--trusted-ca-file", filepath.Join(runtime, "client-ca.pem"),
		"--cert-file", filepath.Join(runtime, "client-cert.pem"), "--key-file", filepath.Join(runtime, "client-key.pem"),
		"--peer-client-cert-auth", "--peer-trusted-ca-file", filepath.Join(runtime, "peer-ca.pem"),
		"--peer-cert-file", filepath.Join(runtime, "peer-cert.pem"), "--peer-key-file", filepath.Join(runtime, "peer-key.pem"),
		"--tls-min-version", "TLS1.3", "--log-level", "warn",
	}, nil
}

func decodeQuorumRecord(raw []byte, target any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(target) != nil || dec.Decode(new(any)) != io.EOF {
		return ErrQuorumNodeConfiguration
	}
	return nil
}

func installedQuorumRuntime() (string, error) {
	for _, path := range []string{quorumLocalETCD, "/usr/bin/etcd"} {
		var info unix.Stat_t
		if err := unix.Lstat(path, &info); err != nil {
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			return "", err
		}
		if info.Uid != 0 || info.Mode&unix.S_IFMT != unix.S_IFREG || info.Mode&0022 != 0 || info.Mode&0100 == 0 {
			return "", errors.New("invalid or writable etcd runtime executable")
		}
		return path, nil
	}
	return "", ErrQuorumRuntimeMissing
}

// InstallQuorumRuntime publishes a verified etcd executable for an upgraded host.
func InstallQuorumRuntime(runtime []byte) error {
	if os.Geteuid() != 0 {
		return ErrQuorumNodeConfiguration
	}
	parent := filepath.Dir(quorumLocalETCD)
	dir, err := openEnrollmentParent(parent)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	return publishQuorumFile(dir, parent, filepath.Base(quorumLocalETCD), runtime, 0755)
}

func publishQuorumFile(parent int, directory, name string, data []byte, mode os.FileMode) error {
	temp, err := os.CreateTemp(directory, ".bbhyper-quorum-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := temp.Chmod(mode); err != nil {
		return err
	}
	if _, err := temp.Write(data); err != nil {
		return err
	}
	if err := errors.Join(temp.Sync(), temp.Close()); err != nil {
		return err
	}
	if err := unix.Linkat(parent, filepath.Base(temp.Name()), parent, name, 0); err != nil {
		if !errors.Is(err, unix.EEXIST) {
			return err
		}
		existing, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		file := os.NewFile(uintptr(existing), name)
		defer file.Close()
		var info unix.Stat_t
		if err := unix.Fstat(existing, &info); err != nil || info.Uid != 0 || info.Mode != unix.S_IFREG|uint32(mode.Perm()) ||
			info.Size != int64(len(data)) {
			return ErrQuorumNodeConfiguration
		}
		actual, err := io.ReadAll(io.LimitReader(file, int64(len(data))+1))
		defer clear(actual)
		if err != nil || !bytes.Equal(actual, data) {
			return ErrQuorumNodeConfiguration
		}
	}
	return unix.Fsync(parent)
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/backend/nodejoin"
	"virtualization-platform/host-os"
)

const (
	joinProfilePath = "/etc/bbhyper/management-join.json"
	joinAgentDir    = "/etc/bbhyper-agent"
)

func managedJoinCommand(flags *flag.FlagSet, args []string, command string) error {
	var file *string
	var deferred *bool
	var address *string
	switch command {
	case "stage-management-join":
		file = flags.String("profile", "", "Management profile issued for this physical host")
	case "fetch-management-join":
		file = flags.String("code-file", "", "Private registration code file, or - for the local agent pipe")
		address = flags.String("address", "", "Approved local IPv4 for a piped code")
	case "fetch-pxe-tpm-join":
		file = flags.String("boot-config", "", "Public PXE management origin and TLS pin")
	}
	if file != nil {
		deferred = flags.Bool("defer", false, "Store the verified profile for the next installed-system boot")
	}
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return errors.New("a local administrator is required to apply the host profile")
	}
	if command == "pxe-tpm-identity" {
		return printPXETPMIdentity()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	lock, err := os.OpenFile(filepath.Join(joinAgentDir, ".managed-join.lock"), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	if file != nil {
		if *file == "" {
			return errors.New("provide the profile, registration code file or PXE boot configuration issued by BBHyper management")
		}
		var err error
		switch command {
		case "fetch-management-join":
			if *file == "-" {
				if _, ok := nodejoin.Address(*address); !ok {
					return nodejoin.ErrPairing
				}
				err = fetchJoinCode(ctx, os.Stdin, *address)
			} else {
				err = fetchManagedJoin(ctx, *file)
			}
		case "fetch-pxe-tpm-join":
			if *deferred {
				return preparePXETPMJoin(ctx, *file)
			}
			err = fetchPXETPMJoin(ctx, *file)
		default:
			err = stageManagedJoin(*file)
		}
		if err != nil {
			return err
		}
		if *deferred {
			return nil
		}
		if err := installManagedJoinUnits(ctx); err != nil {
			return err
		}
		if err := exec.CommandContext(ctx, "/usr/bin/systemctl", "enable", "--now", "bbh-managed-join.timer").Run(); err != nil {
			return err
		}
		return exec.CommandContext(ctx, "/usr/bin/systemctl", "start", "--no-block", "bbh-managed-join.service").Run()
	}
	return applyManagedJoin(ctx)
}

func installManagedJoinUnits(ctx context.Context) error {
	const dir = "/etc/systemd/system"
	installed := false
	for _, unit := range []string{"bbh-managed-join.service", "bbh-managed-join.timer"} {
		path := filepath.Join(dir, unit)
		embedded, err := hostos.ManagedJoinUnits.ReadFile("rootfs/etc/systemd/system/" + unit)
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if err := writeJoinState(path, embedded, 0644); err != nil {
				return err
			}
			installed = true
		case err != nil:
			return err
		case !info.Mode().IsRegular():
			return errors.New("the existing managed join unit is not a regular file")
		default:
			current, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(current, embedded) {
				return errors.New("the existing managed join unit differs from this release")
			}
		}
	}
	if installed {
		return exec.CommandContext(ctx, "/usr/bin/systemctl", "daemon-reload").Run()
	}
	return nil
}

func readJoinProfile(path string) (nodejoin.Profile, []byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nodejoin.Profile{}, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nodejoin.Profile{}, nil, nodejoin.ErrProfile
	}
	data, err := io.ReadAll(io.LimitReader(f, nodejoin.MaxProfileSize+1))
	if err != nil || len(data) > nodejoin.MaxProfileSize {
		clear(data)
		return nodejoin.Profile{}, nil, nodejoin.ErrProfile
	}
	profile, err := nodejoin.DecodeProfile(bytes.NewReader(data))
	if err != nil {
		clear(data)
		return nodejoin.Profile{}, nil, err
	}
	return profile, data, nil
}

func stageManagedJoin(path string) error {
	profile, data, err := readJoinProfile(path)
	defer clear(data)
	if err != nil {
		return err
	}
	return stageJoinProfile(profile, data)
}

func fetchManagedJoin(ctx context.Context, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return nodejoin.ErrPairing
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nodejoin.ErrPairing
	}
	return fetchJoinCode(ctx, file, "")
}

func fetchJoinCode(ctx context.Context, file io.Reader, address string) error {
	code, err := io.ReadAll(io.LimitReader(file, 1201))
	defer clear(code)
	if err != nil || len(code) > 1200 {
		return nodejoin.ErrPairing
	}
	target, err := installedJoinTarget()
	if err != nil {
		return err
	}
	data, err := nodejoin.FetchPairedProfile(ctx, string(code), target)
	defer clear(data)
	if err != nil {
		return err
	}
	profile, err := nodejoin.DecodeProfile(bytes.NewReader(data))
	if err != nil {
		return err
	}
	if address != "" {
		assigned, err := joinAddressAssigned(address)
		if err != nil || !assigned || address != profile.NodeAddress {
			return nodejoin.ErrIdentity
		}
		if _, err := os.Lstat(filepath.Join(joinAgentDir, nodejoin.ListenerDirName)); !errors.Is(err, os.ErrNotExist) {
			return nodejoin.ErrIdentity
		}
	}
	return stageJoinProfile(profile, data)
}

func installedJoinTarget() (nodejoin.PairingTarget, error) {
	banner, err := os.ReadFile("/etc/bbhyper/version")
	version, ok := strings.CutPrefix(strings.TrimSpace(string(banner)), "BBHyper ")
	if err != nil || !ok || version == "" {
		return nodejoin.PairingTarget{}, nodejoin.ErrIdentity
	}
	return nodejoin.PairingTarget{SystemUUID: nodejoin.SystemUUID(), Version: version}, nil
}

func stageJoinProfile(profile nodejoin.Profile, data []byte) error {
	if !matchesJoinHost(profile) || time.Now().After(profile.ExpiresAt) {
		return nodejoin.ErrIdentity
	}
	prior, oldData, err := readJoinProfile(joinProfilePath)
	clear(oldData)
	if err == nil && prior.LaunchID != profile.LaunchID {
		return nodejoin.ErrIdentity
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeJoinState(joinProfilePath, data, 0600)
}

type managedJoinReceipt struct {
	LaunchID string `json:"launchId"`
	nodejoin.Receipt
}

func applyManagedJoin(ctx context.Context) error {
	if data, err := os.ReadFile("/proc/cmdline"); err != nil || slices.Contains(strings.Fields(string(data)), "boot=live") {
		return errors.New("install BBHyper before applying the managed host profile")
	}
	profile, data, err := readJoinProfile(joinProfilePath)
	clear(data)
	if errors.Is(err, os.ErrNotExist) {
		ready, retryErr := retryPXETPMJoin(ctx)
		if retryErr != nil || !ready {
			return retryErr
		}
		profile, data, err = readJoinProfile(joinProfilePath)
		clear(data)
	}
	if err != nil {
		return err
	}
	if !matchesJoinHost(profile) {
		return nodejoin.ErrIdentity
	}
	if err := clearPendingPXEJoin(); err != nil {
		return err
	}
	if time.Now().After(profile.ExpiresAt.Add(time.Hour)) {
		return os.Remove(joinProfilePath)
	}
	assigned, err := joinAddressAssigned(profile.NodeAddress)
	if err != nil || !assigned {
		return errors.New("the approved management IPv4 address is not assigned yet")
	}
	id, err := os.ReadFile(filepath.Join(joinAgentDir, "agent-id"))
	agentID := strings.TrimSpace(string(id))
	if err != nil || !nodejoin.PhysicalID(agentID) {
		return nodejoin.ErrIdentity
	}
	state, err := nodejoin.PrepareListener(joinAgentDir, profile)
	if errors.Is(err, nodejoin.ErrProfile) && time.Now().After(profile.ExpiresAt) {
		return os.Remove(joinProfilePath)
	}
	if err != nil {
		return err
	}
	claim := nodejoin.Claim{AgentID: agentID, Token: state.Token,
		Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: state.Certificate.Certificate[0]}))}
	receipt, err := nodejoin.Enroll(ctx, profile, claim)
	if errors.Is(err, nodejoin.ErrDenied) && time.Now().After(profile.ExpiresAt) {
		return os.Remove(joinProfilePath)
	}
	if err != nil {
		return err
	}
	confirmed := managedJoinReceipt{LaunchID: profile.LaunchID, Receipt: receipt}
	encoded, err := json.Marshal(confirmed)
	if err != nil {
		return err
	}
	if err := writeJoinState(filepath.Join(joinAgentDir, nodejoin.ListenerDirName, "enrolled.json"), encoded, 0600); err != nil {
		return err
	}
	if err := os.Remove(joinProfilePath); err != nil {
		return err
	}
	fmt.Println("BBHyper management has confirmed this host's registration.")
	return nil
}

func matchesJoinHost(profile nodejoin.Profile) bool {
	version, err := os.ReadFile("/etc/bbhyper/version")
	return err == nil && profile.SystemUUID == nodejoin.SystemUUID() && strings.TrimSpace(string(version)) == "BBHyper "+profile.Version
}

func joinAddressAssigned(address string) (bool, error) {
	assigned, err := net.InterfaceAddrs()
	if err != nil {
		return false, err
	}
	for _, current := range assigned {
		ip, err := netip.ParsePrefix(current.String())
		if err == nil && ip.Addr().String() == address {
			return true, nil
		}
	}
	return false, nil
}

func writeJoinState(path string, data []byte, mode os.FileMode) error {
	parent := filepath.Dir(path)
	pending, err := os.CreateTemp(parent, ".bbhyper-join-")
	if err != nil {
		return err
	}
	defer os.Remove(pending.Name())
	if err := pending.Chmod(mode); err != nil {
		_ = pending.Close()
		return err
	}
	_, bodyErr := pending.Write(data)
	if err := errors.Join(bodyErr, pending.Sync(), pending.Close()); err != nil {
		return err
	}
	if err := os.Rename(pending.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(parent)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

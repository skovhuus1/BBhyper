package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/nodejoin"
)

func localPairing(ctx context.Context, _ string, in agent.LocalPairingInput) (agent.LocalPairingState, error) {
	state := agent.LocalPairingState{SystemUUID: nodejoin.SystemUUID(), Version: version, State: "available", Addresses: []string{}}
	addresses, err := net.InterfaceAddrs()
	if err != nil || state.SystemUUID == "" {
		return state, agent.VMError{Code: "node_pair_identity"}
	}
	for _, addr := range addresses {
		prefix, err := netip.ParsePrefix(addr.String())
		if err != nil {
			continue
		}
		ip := prefix.Addr().String()
		if _, ok := nodejoin.Address(ip); ok && !slices.Contains(state.Addresses, ip) {
			state.Addresses = append(state.Addresses, ip)
		}
	}
	if err := readPairingState(&state, "/etc/bbhyper-agent/managed", "/etc/bbhyper/management-join.json"); err != nil {
		return state, err
	}
	if !in.Confirmed {
		return state, nil
	}
	if state.State != "available" || !slices.Contains(state.Addresses, in.Address) {
		return state, agent.VMError{Code: "node_pair_busy"}
	}
	// Use the installer in its own systemd sandbox. Keep the agent filesystem read-only
	// and never put the code in the command line, environment, journal or a temporary file.
	cmd := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--pipe", "--collect", "--wait", "--property=RuntimeMaxSec=50s", "--property=UMask=0077", "--property=PrivateTmp=yes", "--property=ProtectHome=yes", "--property=NoNewPrivileges=yes",
		"/usr/lib/bbhyper/bbhyper-release", "fetch-management-join", "--address", in.Address, "--code-file", "-")
	cmd.Stdin = strings.NewReader(in.Code)
	if err := cmd.Run(); err != nil {
		return state, agent.VMError{Code: "node_pair_failed"}
	}
	state.State = "waiting"
	state.Origin = in.Origin
	state.Address = in.Address
	return state, nil
}

func readPairingState(state *agent.LocalPairingState, dir, profilePath string) error {
	binding, err := os.ReadFile(filepath.Join(dir, "binding.json"))
	if err == nil {
		var b struct{ LaunchID, Origin, Address string }
		if json.Unmarshal(binding, &b) != nil || !nodejoin.PhysicalID(b.LaunchID) {
			return nodejoin.ErrIdentity
		}
		state.State, state.Origin, state.Address = "waiting", b.Origin, b.Address
		receipt, err := os.ReadFile(filepath.Join(dir, "enrolled.json"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		var ack struct {
			LaunchID string
			nodejoin.Receipt
		}
		if err != nil || json.Unmarshal(receipt, &ack) != nil || ack.LaunchID != b.LaunchID || !nodejoin.PhysicalID(ack.HostID) {
			return nodejoin.ErrIdentity
		}
		state.State = "connected"
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := os.ReadFile(profilePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer clear(data)
	p, err := nodejoin.DecodeProfile(bytes.NewReader(data))
	if err != nil {
		return err
	}
	state.State, state.Origin, state.Address = "waiting", p.Origin, p.NodeAddress
	return nil
}

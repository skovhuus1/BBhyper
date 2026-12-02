package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

type SSHAccessCommand struct {
	Enabled  *bool  `json:"enabled,omitempty"`
	Revision string `json:"revision,omitempty"`
}

func (c SSHAccessCommand) Valid() bool {
	if c.Enabled == nil {
		return c.Revision == ""
	}
	return validSSHRevision(c.Revision)
}

type SSHAccessState struct {
	Running  bool   `json:"running"`
	OnBoot   bool   `json:"onBoot"`
	Revision string `json:"revision"`
}

func validSSHRevision(value string) bool {
	if len(value) != 2*sha256.Size {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil && value == strings.ToLower(value)
}

type sshUnit struct {
	name, load, active, files string
}

func (u sshUnit) running() bool {
	return u.active == "active" || u.active == "reloading"
}

func (u sshUnit) onBoot() bool {
	return u.files == "enabled"
}

type sshUnits struct{ service, socket sshUnit }

func (u sshUnits) state() SSHAccessState {
	// Include both unit states so socket activation changes invalidate stale requests.
	data := strings.Join([]string{u.service.load, u.service.active, u.service.files,
		u.socket.load, u.socket.active, u.socket.files}, "\n")
	sum := sha256.Sum256([]byte(data))
	return SSHAccessState{
		Running:  u.service.running() || u.socket.running(),
		OnBoot:   u.service.onBoot() || u.socket.onBoot(),
		Revision: hex.EncodeToString(sum[:]),
	}
}

func (u sshUnits) matches(enabled bool) bool {
	if enabled {
		return (u.service.running() && u.service.onBoot()) ||
			(u.socket.running() && u.socket.onBoot())
	}
	canStart := func(unit sshUnit) bool {
		return unit.running() || unit.active == "activating" ||
			unit.onBoot() || unit.files == "enabled-runtime"
	}
	return !canStart(u.service) && !canStart(u.socket)
}

type sshSystemctl func(context.Context, ...string) ([]byte, error)

func readSSHUnit(ctx context.Context, systemctl sshSystemctl, name string) (sshUnit, error) {
	u := sshUnit{name: name}
	out, err := systemctl(ctx, "show", "--property=LoadState,ActiveState,UnitFileState", name)
	for _, line := range strings.Split(string(out), "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "LoadState":
			u.load = value
		case "ActiveState":
			u.active = value
		case "UnitFileState":
			u.files = value
		}
	}
	if u.load == "not-found" {
		return u, nil
	}
	if err != nil {
		return u, err
	}
	if u.load == "" || u.active == "" || u.files == "" {
		return u, VMError{"ssh_access_unavailable"}
	}
	return u, nil
}

func readSSHUnits(ctx context.Context, systemctl sshSystemctl) (sshUnits, error) {
	service, err := readSSHUnit(ctx, systemctl, "ssh.service")
	if err != nil {
		return sshUnits{}, err
	}
	if service.load == "not-found" {
		return sshUnits{}, VMError{"ssh_access_unsupported"}
	}
	socket, err := readSSHUnit(ctx, systemctl, "ssh.socket")
	return sshUnits{service: service, socket: socket}, err
}

func (l Linux) SSHAccess(ctx context.Context, _ string, command SSHAccessCommand) (SSHAccessState, error) {
	if runtime.GOOS != "linux" {
		return SSHAccessState{}, VMError{"ssh_access_unsupported"}
	}
	return sshAccess(ctx, command, func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "/usr/bin/systemctl",
			append([]string{"--system", "--no-ask-password"}, args...)...).Output()
	})
}

func sshAccess(ctx context.Context, command SSHAccessCommand, systemctl sshSystemctl) (SSHAccessState, error) {
	units, err := readSSHUnits(ctx, systemctl)
	if err != nil {
		return SSHAccessState{}, err
	}
	state := units.state()
	if command.Enabled == nil || units.matches(*command.Enabled) {
		return state, nil
	}
	if state.Revision != command.Revision {
		return SSHAccessState{}, VMError{"ssh_access_changed"}
	}
	if *command.Enabled {
		unit := units.service
		if units.socket.running() || units.socket.onBoot() {
			unit = units.socket
		}
		_, err = systemctl(ctx, "enable", "--now", unit.name)
	} else {
		// Stop both the socket and the daemon so neither can accept new connections.
		names := []string{units.service.name}
		if units.socket.load != "not-found" && units.socket.load != "masked" {
			names = append([]string{units.socket.name}, names...)
		}
		_, err = systemctl(ctx, append([]string{"disable", "--now"}, names...)...)
	}
	if err != nil {
		return SSHAccessState{}, VMError{"ssh_access_unavailable"}
	}
	units, err = readSSHUnits(ctx, systemctl)
	if err != nil {
		return SSHAccessState{}, err
	}
	if !units.matches(*command.Enabled) {
		return SSHAccessState{}, VMError{"ssh_access_unavailable"}
	}
	return units.state(), nil
}

func sshAccessHandler(agentID string, access func(context.Context, string, SSHAccessCommand) (SSHAccessState, error)) http.HandlerFunc {
	handler := timedOperationHandler(agentID, make(chan struct{}, 1), "invalid_ssh_access", access,
		func(id string, input SSHAccessCommand) bool { return id == agentID && input.Valid() }, 8*time.Second)
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifiedControllerTLS(r) {
			writeVM(w, http.StatusForbidden, VMError{"ssh_access_unavailable"})
			return
		}
		handler(w, r)
	}
}

func (c *Client) SSHAccess(ctx context.Context, agentID string, command SSHAccessCommand) (SSHAccessState, error) {
	var state SSHAccessState
	if !ValidID(agentID) || !command.Valid() {
		return state, ErrProtocol
	}
	err := c.jsonOperation(ctx, agentID, "/v1/ssh-access/"+agentID, command, &state)
	if err == nil && !validSSHRevision(state.Revision) {
		return SSHAccessState{}, ErrProtocol
	}
	return state, err
}

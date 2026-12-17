package agent

import (
	"context"
	"strings"
	"time"

	"virtualization-platform/backend/nodejoin"
)

type LocalPairingInput struct {
	Code      string `json:"code"`
	Origin    string `json:"origin"`
	Address   string `json:"address"`
	Confirmed bool   `json:"confirmed"`
}

func (in LocalPairingInput) Valid() bool {
	if in == (LocalPairingInput{}) {
		return true
	} // read status
	_, ok := nodejoin.Address(in.Address)
	origin, fragment, found := strings.Cut(in.Code, "/#bbh1.")
	return in.Confirmed && ok && found && len(in.Code) <= 1200 && len(fragment) == 87 && origin == in.Origin && strings.HasPrefix(origin, "https://")
}

type LocalPairingState struct {
	SystemUUID string   `json:"systemUuid"`
	Version    string   `json:"version"`
	Addresses  []string `json:"addresses"`
	State      string   `json:"state"`
	Origin     string   `json:"origin,omitempty"`
	Address    string   `json:"address,omitempty"`
}

func (c *Client) LocalPairing(ctx context.Context, id string, input LocalPairingInput) (LocalPairingState, error) {
	var state LocalPairingState
	if c.endpoint != "https://127.0.0.1:9450" || !ValidID(id) || !input.Valid() {
		return state, ErrConfiguration
	}
	req, err := c.operationRequest(ctx, id, "/v1/local-pairing/"+id, input)
	if err != nil {
		return state, err
	}
	client := c.longClient(55 * time.Second)
	defer client.CloseIdleConnections()
	err = requestJSON(client, req, &state, 16384)
	return state, err
}

// StageLocalPairing uses the same private systemd connection as the boot updater.
// The transient request lives in a 0700 directory on the appliance's writable
// /run tmpfs, never in the journal, environment or command line.
func StageLocalPairing(ctx context.Context, in LocalPairingInput) error {
	if !in.Confirmed || !in.Valid() {
		return ErrConfiguration
	}
	data := []byte(in.Code)
	defer clear(data)
	_, _, err := runLocalSystemService(ctx, "/run/bbhyper-console-preview", data, 50*time.Second,
		&systemServiceSandbox{hostNetwork: true, stopOnCancel: true, privateTmp: true},
		"/usr/lib/bbhyper/bbhyper-release", "fetch-management-join", "--address", in.Address, "--code-file", "-")
	return err
}

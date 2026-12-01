package nodepreflight

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"

	"golang.org/x/crypto/ssh"
	"virtualization-platform/backend/agent"
	"virtualization-platform/update-engine"
)

var ErrActivationRejected = errors.New("the node rejected agent activation")

type Activation struct {
	ID         string
	ManifestID string
	Channel    string
	Version    string
	Controller []byte
	Verifier   string
	Keys       []ed25519.PublicKey
}

// Activate uses the SSH host key recorded in preflight. The controller's
// certificate is public, and the node generates its own server private key.
func (s *Service) Activate(ctx context.Context, request Request, approved Report, settings Activation) (update.BootstrapAgentReceipt, error) {
	defer request.Clear()
	address, err := netip.ParseAddr(approved.IP)
	if err != nil || !permittedIP(address) || !agent.ValidID(settings.ID) || !update.ValidID(settings.ManifestID) ||
		!update.ValidVersion(settings.Version) || !update.ValidChannel(settings.Channel) || len(settings.Controller) == 0 || len(settings.Controller) > 64<<10 ||
		(approved.Status != "compatible" && approved.Status != "review_required") {
		return update.BootstrapAgentReceipt{}, ErrBootstrapReview
	}
	verifier, size, err := openVerifier(settings.Verifier)
	if err != nil {
		return update.BootstrapAgentReceipt{}, err
	}
	defer verifier.Close()
	if len(settings.Keys) == 0 || len(settings.Keys) > update.MaxBootstrapKeys {
		return update.BootstrapAgentReceipt{}, ErrBootstrapSource
	}
	var trust []byte
	for _, key := range settings.Keys {
		if len(key) != ed25519.PublicKeySize {
			return update.BootstrapAgentReceipt{}, ErrBootstrapSource
		}
		trust = append(trust, key...)
	}
	request.Target, request.IP, request.Fingerprint = approved.Target, approved.IP, approved.Fingerprint
	ctx, cancel := context.WithTimeout(ctx, BootstrapTimeout)
	defer cancel()
	var receipt update.BootstrapAgentReceipt
	_, err = s.inspect(ctx, request, func(current Report, client *ssh.Client) error {
		if !sameActivationInventory(approved, current) {
			return ErrBootstrapChanged
		}
		var err error
		receipt, err = sendActivation(client, verifier, size, trust, settings, address.Unmap().String())
		return err
	})
	if ctx.Err() != nil {
		return update.BootstrapAgentReceipt{}, ctx.Err()
	}
	return receipt, err
}

func sameActivationInventory(approved, current Report) bool {
	if approved.Status == "unsupported" || current.Status == "unsupported" {
		return false
	}
	// An installed kernel and the managed agent can change these fields before
	// a retry. The native command ties that agent to the approved activation.
	approved.OS.Kernel, current.OS.Kernel = "", ""
	approved.Status, current.Status = "", ""
	approved.Findings, current.Findings = activationFindings(approved.Findings), activationFindings(current.Findings)
	approved.Services, current.Services = activationServices(approved.Services), activationServices(current.Services)
	return sameBootstrapInventory(approved, current)
}

func activationFindings(values []string) []string {
	return slices.DeleteFunc(slices.Clone(values), func(value string) bool { return value == "existing_bbhyper" })
}

func activationServices(values []string) []string {
	return slices.DeleteFunc(slices.Clone(values), func(value string) bool { return value == "bbh-remote-agent.service" })
}

// Arguments inserted into the command are checked lengths, UUIDs, IP literals,
// the approved channel, and a manifest hash. Credentials are streamed on stdin.
const activationCommand = `set -eu
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077
work=$(mktemp -d /var/tmp/bbhyper-activate.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
trap 'exit 1' HUP INT TERM
head -c %d > "$work/verifier"
head -c %d > "$work/trust"
head -c %d > "$work/controller.crt"
chmod 0700 "$work/verifier"
"$work/verifier" activate-bootstrap --expect-manifest %s --channel %s --node-id %s --address %s --controller-certificate "$work/controller.crt" --trust-file "$work/trust"`

func sendActivation(client *ssh.Client, verifier io.Reader, size int64, trust []byte, settings Activation, address string) (update.BootstrapAgentReceipt, error) {
	session, err := client.NewSession()
	if err != nil {
		return update.BootstrapAgentReceipt{}, ErrActivationRejected
	}
	defer session.Close()
	session.Stdin = io.MultiReader(io.LimitReader(verifier, size), bytes.NewReader(trust), bytes.NewReader(settings.Controller))
	stdout, err := session.StdoutPipe()
	if err != nil {
		return update.BootstrapAgentReceipt{}, ErrActivationRejected
	}
	command := fmt.Sprintf(activationCommand, size, len(trust), len(settings.Controller), settings.ManifestID, settings.Channel, settings.ID, address)
	if err := session.Start(command); err != nil {
		return update.BootstrapAgentReceipt{}, ErrActivationRejected
	}
	reader := bufio.NewReaderSize(stdout, 16<<10)
	line, err := reader.ReadSlice('\n')
	var receipt update.BootstrapAgentReceipt
	if err != nil || json.Unmarshal(line, &receipt) != nil || receipt.AgentID != settings.ID || receipt.ManifestID != settings.ManifestID ||
		receipt.Version != settings.Version || receipt.Endpoint != "https://"+net.JoinHostPort(address, "9450") ||
		!agent.ValidToken(receipt.Token) || len(receipt.Certificate) == 0 {
		return update.BootstrapAgentReceipt{}, ErrActivationRejected
	}
	if _, err := reader.ReadByte(); err != io.EOF {
		return update.BootstrapAgentReceipt{}, ErrActivationRejected
	}
	if err := session.Wait(); err != nil {
		return update.BootstrapAgentReceipt{}, ErrActivationRejected
	}
	return receipt, nil
}

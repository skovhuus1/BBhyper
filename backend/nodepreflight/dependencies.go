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
	"slices"
	"time"

	"golang.org/x/crypto/ssh"
	"virtualization-platform/update-engine"
)

const DependencyBootstrapTimeout = 30 * time.Minute

var ErrDependenciesRejected = errors.New("the node did not complete offline Debian dependency installation")

func (s *Service) InstallDependencies(ctx context.Context, request Request, approved Report, bundle *update.DependencyDelivery,
	verifier string, keys []ed25519.PublicKey) (update.DependencyBootstrapResponse, error) {
	defer request.Clear()
	if (approved.Status != "compatible" && approved.Status != "review_required") || slices.Contains(approved.Findings, "existing_bbhyper") {
		return update.DependencyBootstrapResponse{}, ErrBootstrapReview
	}
	if bundle == nil || !update.ValidID(bundle.Profile.ManifestID) || bundle.Profile.Bytes <= 0 {
		return update.DependencyBootstrapResponse{}, ErrBootstrapSource
	}
	trust, err := bootstrapKeys(keys)
	if err != nil {
		return update.DependencyBootstrapResponse{}, err
	}
	tool, size, err := openVerifier(verifier)
	if err != nil {
		return update.DependencyBootstrapResponse{}, err
	}
	defer tool.Close()
	request.Target, request.IP, request.Fingerprint = approved.Target, approved.IP, approved.Fingerprint
	ctx, stop := context.WithTimeout(ctx, DependencyBootstrapTimeout)
	defer stop()
	var receipt update.DependencyBootstrapResponse
	_, err = s.inspect(ctx, request, func(current Report, client *ssh.Client) error {
		if !sameBootstrapInventory(approved, current) {
			return ErrBootstrapChanged
		}
		if current.VarFreeBytes < uint64(bundle.Profile.Bytes+size) {
			return ErrBootstrapSpace
		}
		var err error
		receipt, err = sendDependencyBundle(ctx, client, tool, size, trust, bundle, current.VarFreeBytes)
		return err
	})
	if ctx.Err() != nil {
		return update.DependencyBootstrapResponse{}, ctx.Err()
	}
	return receipt, err
}

const dependencyBootstrapCommand = `set -eu
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077
work=$(mktemp -d /var/tmp/bbhyper-receive-deps.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
trap 'exit 1' HUP INT TERM
head -c %d > "$work/verifier"
head -c %d > "$work/trust"
chmod 0700 "$work/verifier"
"$work/verifier" receive-dependencies --expect-manifest %s --trust-file "$work/trust"`

func sendDependencyBundle(ctx context.Context, client *ssh.Client, tool io.Reader, size int64, trust []byte,
	bundle *update.DependencyDelivery, free uint64) (update.DependencyBootstrapResponse, error) {
	session, err := client.NewSession()
	if err != nil {
		return update.DependencyBootstrapResponse{}, ErrDependenciesRejected
	}
	defer session.Close()
	input, err := session.StdinPipe()
	if err != nil {
		return update.DependencyBootstrapResponse{}, ErrDependenciesRejected
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		return update.DependencyBootstrapResponse{}, ErrDependenciesRejected
	}
	command := fmt.Sprintf(dependencyBootstrapCommand, size, len(trust), bundle.Profile.ManifestID)
	if err := session.Start(command); err != nil {
		return update.DependencyBootstrapResponse{}, ErrDependenciesRejected
	}
	if _, err := io.Copy(input, io.MultiReader(io.LimitReader(tool, size), bytes.NewReader(trust))); err != nil {
		return update.DependencyBootstrapResponse{}, ErrDependenciesRejected
	}
	reader := bufio.NewReaderSize(stdout, 64<<10)
	message, err := readDependencyResponse(reader)
	if err != nil {
		return update.DependencyBootstrapResponse{}, err
	}
	if message.State == "send" && message.Receipt == nil {
		if free < uint64(2*bundle.Profile.Bytes+size) {
			return update.DependencyBootstrapResponse{}, ErrBootstrapSpace
		}
		sendErr := bundle.Send(ctx, input)
		_ = input.Close()
		if sendErr != nil {
			return update.DependencyBootstrapResponse{}, ErrDependenciesRejected
		}
		message, err = readDependencyResponse(reader)
		if err != nil {
			return update.DependencyBootstrapResponse{}, err
		}
	} else {
		_ = input.Close()
		if !message.Reused {
			return update.DependencyBootstrapResponse{}, ErrDependenciesRejected
		}
	}
	if message.State != "installed" || message.Receipt == nil || message.Receipt.Simulated ||
		message.Receipt.ManifestID != bundle.Profile.ManifestID || !slices.Equal(message.Receipt.Packages, bundle.Profile.Packages) {
		return update.DependencyBootstrapResponse{}, ErrDependenciesRejected
	}
	kernel := message.Receipt.Kernel
	if slices.Contains(bundle.Profile.Packages, update.DebianKernelPackage) != (kernel != nil) || (kernel != nil && !kernel.Valid()) {
		return update.DependencyBootstrapResponse{}, ErrDependenciesRejected
	}
	if _, err := reader.ReadByte(); err != io.EOF {
		return update.DependencyBootstrapResponse{}, ErrDependenciesRejected
	}
	if err := session.Wait(); err != nil {
		return update.DependencyBootstrapResponse{}, ErrDependenciesRejected
	}
	return message, nil
}

func readDependencyResponse(reader *bufio.Reader) (update.DependencyBootstrapResponse, error) {
	var message update.DependencyBootstrapResponse
	line, err := reader.ReadSlice('\n')
	if err != nil || json.Unmarshal(line, &message) != nil {
		return update.DependencyBootstrapResponse{}, ErrDependenciesRejected
	}
	return message, nil
}

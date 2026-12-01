package nodepreflight

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"debug/elf"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"time"

	"golang.org/x/crypto/ssh"
	"virtualization-platform/update-engine"
)

const BootstrapTimeout = 12 * time.Minute

var (
	ErrBootstrapChanged  = errors.New("the node inventory changed since preflight")
	ErrBootstrapReview   = errors.New("the preflight must allow and explicitly approve bootstrap staging")
	ErrBootstrapSource   = errors.New("bootstrap verifier or trusted keys are unavailable")
	ErrBootstrapRejected = errors.New("the node did not verify the bootstrap package")
	ErrBootstrapSpace    = errors.New("the node does not have enough free space for staging")
)

// StageBootstrap binds delivery to the saved host key and rechecks the approved
// inventory in the same authenticated session that transfers the package.
func (s *Service) StageBootstrap(ctx context.Context, request Request, approved Report, reviewed bool, transfer *update.Delivery,
	verifier string, keys []ed25519.PublicKey) (update.StagedUpdate, error) {
	defer request.Clear()
	if (approved.Status != "compatible" && approved.Status != "review_required") || slices.Contains(approved.Findings, "existing_bbhyper") ||
		(approved.Status == "review_required" && !reviewed) {
		return update.StagedUpdate{}, ErrBootstrapReview
	}
	if transfer == nil || !update.ValidID(transfer.ID) || !update.ValidChannel(transfer.Manifest.Channel) ||
		transfer.Size <= 0 || transfer.Size > update.MaxDeliveryBytes {
		return update.StagedUpdate{}, ErrBootstrapSource
	}
	trust, err := bootstrapKeys(keys)
	if err != nil {
		return update.StagedUpdate{}, err
	}
	tool, size, err := openVerifier(verifier)
	if err != nil {
		return update.StagedUpdate{}, err
	}
	defer tool.Close()
	request.Target, request.IP, request.Fingerprint = approved.Target, approved.IP, approved.Fingerprint
	ctx, stop := context.WithTimeout(ctx, BootstrapTimeout)
	defer stop()
	var staged update.StagedUpdate
	_, err = s.inspect(ctx, request, func(current Report, client *ssh.Client) error {
		if !sameBootstrapInventory(approved, current) {
			return ErrBootstrapChanged
		}
		if current.VarFreeBytes < uint64(transfer.Size+size) {
			return ErrBootstrapSpace
		}
		var err error
		staged, err = sendBootstrap(client, tool, size, trust, transfer)
		return err
	})
	if ctx.Err() != nil {
		return update.StagedUpdate{}, ctx.Err()
	}
	return staged, err
}

func bootstrapKeys(keys []ed25519.PublicKey) ([]byte, error) {
	if len(keys) == 0 || len(keys) > update.MaxBootstrapKeys {
		return nil, ErrBootstrapSource
	}
	trust := make([]byte, 0, len(keys)*ed25519.PublicKeySize)
	for _, key := range keys {
		if len(key) != ed25519.PublicKeySize {
			return nil, ErrBootstrapSource
		}
		trust = append(trust, key...)
	}
	return trust, nil
}

func sameBootstrapInventory(approved, current Report) bool {
	approved.InspectedAt, current.InspectedAt = time.Time{}, time.Time{}
	approved.RootFreeBytes, current.RootFreeBytes = 0, 0
	approved.VarFreeBytes, current.VarFreeBytes = 0, 0
	before, err := json.Marshal(approved)
	if err != nil {
		return false
	}
	after, err := json.Marshal(current)
	return err == nil && bytes.Equal(before, after)
}

func openVerifier(path string) (*os.File, int64, error) {
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() <= 0 || before.Size() > 64<<20 {
		return nil, 0, ErrBootstrapSource
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, ErrBootstrapSource
	}
	info, err := file.Stat()
	if err != nil || !os.SameFile(before, info) || info.Size() != before.Size() {
		file.Close()
		return nil, 0, ErrBootstrapSource
	}
	program, err := elf.NewFile(file)
	if err != nil || program.Machine != elf.EM_X86_64 || (program.Type != elf.ET_EXEC && program.Type != elf.ET_DYN) {
		file.Close()
		return nil, 0, ErrBootstrapSource
	}
	return file, info.Size(), nil
}

// The formatted arguments are checked decimal lengths, a fixed channel name,
// and a hex digest. Credentials and browser input never enter the shell.
const bootstrapCommand = `set -eu
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077
work=$(mktemp -d /var/tmp/bbhyper-bootstrap.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
trap 'exit 1' HUP INT TERM
head -c %d > "$work/verifier"
head -c %d > "$work/trust"
chmod 0700 "$work/verifier"
"$work/verifier" receive-bootstrap --id %s --channel %s --length %d --trust-file "$work/trust"`

func sendBootstrap(client *ssh.Client, tool io.Reader, size int64, trust []byte, transfer *update.Delivery) (update.StagedUpdate, error) {
	session, err := client.NewSession()
	if err != nil {
		return update.StagedUpdate{}, ErrBootstrapRejected
	}
	defer session.Close()
	input, err := session.StdinPipe()
	if err != nil {
		return update.StagedUpdate{}, ErrBootstrapRejected
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		return update.StagedUpdate{}, ErrBootstrapRejected
	}
	command := fmt.Sprintf(bootstrapCommand, size, len(trust), transfer.ID, transfer.Manifest.Channel, transfer.Size)
	if err := session.Start(command); err != nil {
		return update.StagedUpdate{}, ErrBootstrapRejected
	}
	if _, err := io.CopyN(input, tool, size); err != nil {
		return update.StagedUpdate{}, ErrBootstrapRejected
	}
	if _, err := io.Copy(input, bytes.NewReader(trust)); err != nil {
		return update.StagedUpdate{}, ErrBootstrapRejected
	}
	reader := bufio.NewReaderSize(stdout, 16*1024)
	message, err := readBootstrapResponse(reader)
	if err != nil {
		return update.StagedUpdate{}, err
	}
	if message.State == "send" && message.Release == nil {
		// A parallel delivery may already have published this exact cache slot.
		// The signed receipt and normal exit still decide whether staging succeeded.
		_, _ = io.CopyN(input, transfer, transfer.Size)
		_ = input.Close()
		message, err = readBootstrapResponse(reader)
		if err != nil {
			return update.StagedUpdate{}, err
		}
	} else {
		_ = input.Close()
		if message.Release == nil || !message.Release.Reused {
			return update.StagedUpdate{}, ErrBootstrapRejected
		}
	}
	if message.State != "staged" || message.Release == nil || message.Release.ID != transfer.ID ||
		!reflect.DeepEqual(message.Release.Manifest, transfer.Manifest) {
		return update.StagedUpdate{}, ErrBootstrapRejected
	}
	if _, err := reader.ReadByte(); err != io.EOF {
		return update.StagedUpdate{}, ErrBootstrapRejected
	}
	if err := session.Wait(); err != nil {
		return update.StagedUpdate{}, ErrBootstrapRejected
	}
	return *message.Release, nil
}

func readBootstrapResponse(reader *bufio.Reader) (update.BootstrapResponse, error) {
	var message update.BootstrapResponse
	line, err := reader.ReadSlice('\n')
	if err != nil || json.Unmarshal(line, &message) != nil {
		return update.BootstrapResponse{}, ErrBootstrapRejected
	}
	return message, nil
}

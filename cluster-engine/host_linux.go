//go:build linux

package cluster

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

var ErrOwnershipConfiguration = errors.New("the host's cluster ownership configuration is unavailable or invalid")

type hostOwnershipConfig struct {
	ClusterID     string   `json:"clusterId"`
	EtcdClusterID uint64   `json:"etcdClusterId"`
	Endpoints     []string `json:"endpoints"`
}

// AuthorizeNodeClaim checks a VM claim against the boot and current quorum.
// The node's protected configuration provides the quorum CA and client key.
func AuthorizeNodeClaim(ctx context.Context, directory string, node NodeBoot, claim Claim) error {
	if !claim.Valid() || claim.Owner != node {
		return ErrOwnershipConflict
	}
	config, err := readHostOwnership(directory, claim.VM.ClusterID)
	if err != nil {
		return err
	}
	store, closeStore, err := OpenOwnershipStore(ctx, config)
	if err != nil {
		return err
	}
	defer closeStore()
	return store.Authorize(ctx, claim)
}

// ReadCompletedHostHandoff reads the proof and claim together from quorum.
func ReadCompletedHostHandoff(ctx context.Context, directory string, vm VM, node NodeBoot, id string) (Handoff, Claim, error) {
	current, err := ReadHostHandoffState(ctx, directory, vm, node, id)
	if err != nil {
		return Handoff{}, Claim{}, err
	}
	return current.Fenced.Handoff, current.Claim, nil
}

// ConfirmHostPlannedVMRestart authorizes adoption of only the reviewed local
// definition on the exact new Linux boot in the durable handoff.
func ConfirmHostPlannedVMRestart(ctx context.Context, directory string, node NodeBoot, plan PlannedVMRestart) error {
	if !plan.Valid() || plan.Handoff.Destination != node {
		return ErrOwnershipConflict
	}
	current, err := ReadHostHandoffState(ctx, directory, plan.Handoff.Previous.VM, node, plan.Handoff.ID)
	if err != nil {
		return err
	}
	if !plan.matches(current) {
		return ErrOwnershipConflict
	}
	return nil
}

// ReadHostHandoffState includes activation state. Only the boot that received
// the transfer can use the completed handoff.
func ReadHostHandoffState(ctx context.Context, directory string, vm VM, node NodeBoot, id string) (Ownership, error) {
	if !vm.valid() || !node.valid() || !uuidPattern.MatchString(id) {
		return Ownership{}, ErrOwnershipConflict
	}
	config, err := readHostOwnership(directory, vm.ClusterID)
	if err != nil {
		return Ownership{}, err
	}
	store, closeStore, err := OpenOwnershipStore(ctx, config)
	if err != nil {
		return Ownership{}, err
	}
	defer closeStore()
	current, err := store.Observe(ctx, vm)
	if err != nil {
		return Ownership{}, err
	}
	if current.Pending != nil {
		return Ownership{}, ErrOwnershipInHandoff
	}
	if current.Fenced == nil {
		return Ownership{}, ErrFencingUnconfirmed
	}
	move := current.Fenced.Handoff
	if move.LiveMigration || move.ID != id || move.Destination != node || !current.completed(move) {
		return Ownership{}, ErrOwnershipConflict
	}
	return current, nil
}

// ConfirmHostLiveMigrationCutover permits the source to advance the QEMU
// switchover and retire the outgoing process for this exact sealed operation.
func ConfirmHostLiveMigrationCutover(ctx context.Context, directory string, node NodeBoot, move Handoff) error {
	return confirmPendingHostLiveMigration(ctx, directory, node, move.Previous.Owner, move, liveMigrationCutover)
}

// ConfirmHostLiveMigrationDestinationCutover allows the reserved receiver to
// finalize its disk while quorum still records the original owner.
func ConfirmHostLiveMigrationDestinationCutover(ctx context.Context, directory string, node NodeBoot, move Handoff) error {
	return confirmPendingHostLiveMigration(ctx, directory, node, move.Destination, move, liveMigrationCutover)
}

// ConfirmHostLiveMigrationSourceReadiness permits a readiness observation at
// the original source boot while the operation can still be cancelled.
func ConfirmHostLiveMigrationSourceReadiness(ctx context.Context, directory string, node NodeBoot, move Handoff) error {
	return confirmPendingHostLiveMigration(ctx, directory, node, move.Previous.Owner, move, liveMigrationReserved)
}

// ConfirmHostLiveMigrationPreparation permits only the reserved receiving boot
// to stage an incoming QEMU. This check grants preparation, and the separate
// committed-ownership check governs activation.
func ConfirmHostLiveMigrationPreparation(ctx context.Context, directory string, node NodeBoot, move Handoff) error {
	return confirmPendingHostLiveMigration(ctx, directory, node, move.Destination, move, liveMigrationReserved)
}

// ConfirmHostLiveMigrationInspection binds an inspection to the current
// owner and the exact local boot before the VM is reserved.
func ConfirmHostLiveMigrationInspection(ctx context.Context, directory string, node NodeBoot, move Handoff, receiving bool) error {
	expected := move.Previous.Owner
	if receiving {
		expected = move.Destination
	}
	if !move.ValidForLiveMigration() || node != expected {
		return ErrOwnershipConflict
	}
	state, err := readHostLiveMigration(ctx, directory, move)
	if err != nil {
		return err
	}
	if state.ownership.Claim != move.Previous || state.record.Phase != "" {
		return ErrOwnershipConflict
	}
	if state.ownership.Pending != nil {
		return ErrOwnershipInHandoff
	}
	return nil
}

// ConfirmHostLiveMigrationCancellation permits the reserved receiving boot to
// discard its local preparation after quorum has closed the cutover path.
func ConfirmHostLiveMigrationCancellation(ctx context.Context, directory string, node NodeBoot, move Handoff) error {
	return confirmPendingHostLiveMigration(ctx, directory, node, move.Destination, move, liveMigrationCancelling)
}

// ConfirmHostLiveMigrationSourceCancellation permits cancellation at the
// original running boot once quorum has closed the cutover path.
func ConfirmHostLiveMigrationSourceCancellation(ctx context.Context, directory string, node NodeBoot, move Handoff) error {
	return confirmPendingHostLiveMigration(ctx, directory, node, move.Previous.Owner, move, liveMigrationCancelling)
}

func confirmPendingHostLiveMigration(ctx context.Context, directory string, actual, expected NodeBoot, move Handoff, phase liveMigrationPhase) error {
	if !move.LiveMigration || !move.valid() || actual != expected {
		return ErrOwnershipConflict
	}
	state, err := readHostLiveMigration(ctx, directory, move)
	if err != nil {
		return err
	}
	if state.record.Phase != phase || !state.pending(move) {
		return ErrOwnershipConflict
	}
	return nil
}

// ReadHostLiveMigrationDestination confirms ownership and the source exit for
// the exact destination boot before the already staged QEMU can be resumed.
func ReadHostLiveMigrationDestination(ctx context.Context, directory string, node NodeBoot, move Handoff) (Claim, error) {
	if !move.LiveMigration || !move.valid() || move.Destination != node {
		return Claim{}, ErrOwnershipConflict
	}
	state, err := readHostLiveMigration(ctx, directory, move)
	if err != nil {
		return Claim{}, err
	}
	if state.record.Phase != liveMigrationCommitted || !state.ownership.completed(move) ||
		!liveMigrationSourceEvidence.MatchString(state.ownership.Fenced.Evidence) {
		return Claim{}, ErrOwnershipConflict
	}
	return state.ownership.Claim, nil
}

func readHostLiveMigration(ctx context.Context, directory string, move Handoff) (liveMigrationState, error) {
	config, err := readHostOwnership(directory, move.Previous.VM.ClusterID)
	if err != nil {
		return liveMigrationState{}, err
	}
	store, closeStore, err := OpenOwnershipStore(ctx, config)
	if err != nil {
		return liveMigrationState{}, err
	}
	defer closeStore()
	return store.readLiveMigration(ctx, move)
}

// ConfirmHostHAStart commits the observed start for this exact fenced claim.
func ConfirmHostHAStart(ctx context.Context, directory string, move Handoff, guest *HAGuestCheckTarget) error {
	if os.Geteuid() != 0 || !move.valid() || move.HAApproval == "" {
		return ErrOwnershipConflict
	}
	config, err := readHostOwnership(directory, move.Previous.VM.ClusterID)
	if err != nil {
		return err
	}
	store, closeStore, err := OpenOwnershipStore(ctx, config)
	if err != nil {
		return err
	}
	defer closeStore()
	return store.confirmHAStart(ctx, move, guest)
}

func readHostOwnership(directory, clusterID string) (OwnershipConnection, error) {
	_, conn, err := loadHostOwnership(directory, clusterID)
	return conn, err
}

func loadHostOwnership(directory, clusterID string) (string, OwnershipConnection, error) {
	fd, err := openOwnershipDirectory(directory)
	if err != nil {
		return "", OwnershipConnection{}, err
	}
	defer unix.Close(fd)
	return loadOwnershipCredentials(clusterID, func(name string, maximum int64) ([]byte, error) {
		return readOwnershipFile(fd, name, maximum)
	})
}

func loadOwnershipCredentials(clusterID string, read func(string, int64) ([]byte, error)) (string, OwnershipConnection, error) {
	raw, err := read("quorum.json", 8<<10)
	if err != nil {
		return "", OwnershipConnection{}, err
	}
	var config hostOwnershipConfig
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&config); err != nil || dec.Decode(new(any)) != io.EOF ||
		!uuidPattern.MatchString(config.ClusterID) || (clusterID != "" && config.ClusterID != clusterID) {
		return "", OwnershipConnection{}, ErrOwnershipConfiguration
	}
	ca, err := read("ca.pem", 64<<10)
	if err != nil {
		return "", OwnershipConnection{}, err
	}
	trust := x509.NewCertPool()
	if !trust.AppendCertsFromPEM(ca) {
		return "", OwnershipConnection{}, ErrOwnershipConfiguration
	}
	cert, err := read("client.pem", 64<<10)
	if err != nil {
		return "", OwnershipConnection{}, err
	}
	key, err := read("client-key.pem", 64<<10)
	if err != nil {
		return "", OwnershipConnection{}, err
	}
	defer clear(key)
	identity, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return "", OwnershipConnection{}, ErrOwnershipConfiguration
	}
	return config.ClusterID, OwnershipConnection{Endpoints: config.Endpoints, ClusterID: config.EtcdClusterID, Trust: trust, ClientCert: identity}, nil
}

func openOwnershipDirectory(directory string) (int, error) {
	fd, err := unix.Open(directory, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("%w: %w", ErrOwnershipConfiguration, err)
	}
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil || info.Uid != 0 || info.Mode&0077 != 0 {
		_ = unix.Close(fd)
		return -1, ErrOwnershipConfiguration
	}
	return fd, nil
}

func readOwnershipFile(directory int, name string, maximum int64) ([]byte, error) {
	fd, err := unix.Openat(directory, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrOwnershipConfiguration, err)
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil || info.Mode&unix.S_IFMT != unix.S_IFREG ||
		info.Uid != 0 || info.Mode&0077 != 0 || info.Size == 0 || info.Size > maximum {
		return nil, ErrOwnershipConfiguration
	}
	data, err := io.ReadAll(io.LimitReader(file, maximum+1))
	if err != nil || int64(len(data)) > maximum {
		return nil, ErrOwnershipConfiguration
	}
	return data, nil
}

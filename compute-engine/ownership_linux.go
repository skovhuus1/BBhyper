//go:build linux

package compute

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/storage-engine"
)

const (
	clusterConfigDir   = "/etc/bbhyper"
	ownershipDirectory = clusterConfigDir + "/ownership"
	fencingDirectory   = "/etc/bbhyper/fencing"
	ownershipPermit    = "ownership.permit"
)

func EnableLocalHostHeartbeat(ctx context.Context) (cluster.HostPresence, error) {
	node, err := localOwnershipNode()
	if err != nil {
		return cluster.HostPresence{}, err
	}
	return cluster.EnableHostHeartbeat(ctx, node)
}

func ChangeLocalHAProtection(ctx context.Context, request cluster.HAProtectionChange) (cluster.HAProtection, error) {
	node, err := localOwnershipNode()
	if err != nil {
		return cluster.HAProtection{}, err
	}
	return cluster.ChangeHostHAProtection(ctx, node.NodeID, request)
}

var systemdInvocationID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func CheckVMOwnership(ctx context.Context, d Definition) error {
	if !d.Clustered() {
		return nil
	}
	node, err := localOwnershipNode()
	if err != nil {
		return err
	}
	directory, _, e := vmAuthority(d)
	if e != nil {
		return fmt.Errorf("%w: %w", ErrVMOwnership, e)
	}
	if directory != ownershipDirectory {
		if e = authorizeFederated(ctx, d, node, directory); e != nil {
			return fmt.Errorf("%w: %w", ErrVMOwnership, e)
		}
		return nil
	}
	err = cluster.AuthorizeNodeClaim(ctx, ownershipDirectory, node, d.Ownership)
	if errors.Is(err, cluster.ErrOwnershipRecoveryHeld) {
		err = checkRecoveredDiskOwnership(ctx, node, d)
		if errors.Is(err, cluster.ErrOwnershipRecoveryHeld) {
			// The seal can be removed between the two ownership reads.
			err = cluster.AuthorizeNodeClaim(ctx, ownershipDirectory, node, d.Ownership)
		}
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrVMOwnership, err)
	}
	return nil
}

func checkRecoveredDiskOwnership(ctx context.Context, node cluster.NodeBoot, d Definition) error {
	writer, err := cluster.AuthorizeRecoveredNodeClaim(ctx, ownershipDirectory, node, d.Ownership)
	if err != nil {
		return err
	}
	if d.ZFSVolume.Valid() {
		if writer.Disk.Volume != d.ZFSVolume {
			return cluster.ErrRecoveryDiskUnconfirmed
		}
		return nil
	}
	if writer.Disk.LocalDiskIdentity == "" {
		return cluster.ErrRecoveryDiskUnconfirmed
	}
	layout, err := InspectVMState("/var/lib", d.ID)
	if err != nil || !layout.Disk {
		return errors.Join(cluster.ErrRecoveryDiskUnconfirmed, err)
	}
	file, _, err := openImportDisk(layout.diskPath)
	if err != nil {
		return errors.Join(cluster.ErrRecoveryDiskUnconfirmed, err)
	}
	defer file.Close()
	identity, err := storage.LocalDiskIdentity(ctx, file)
	if err != nil || identity != writer.Disk.LocalDiskIdentity {
		return errors.Join(cluster.ErrRecoveryDiskUnconfirmed, err)
	}
	return nil
}

func TransferVMOwnership(ctx context.Context, id string, previous cluster.Claim) (cluster.Claim, error) {
	node, err := localOwnershipNode()
	if err != nil {
		return cluster.Claim{}, err
	}
	move := cluster.Handoff{ID: id, Previous: previous, Destination: node}
	return cluster.TransferRedfishClaim(ctx, ownershipDirectory, fencingDirectory, move)
}

func InstallVMOwnershipEnrollment(ctx context.Context, bundle cluster.OwnershipEnrollment) error {
	node, err := localOwnershipNode()
	if err != nil {
		return err
	}
	return cluster.InstallOwnershipEnrollment(ctx, clusterConfigDir, node.NodeID, bundle)
}

func ConfigureLocalQuorumNode(ctx context.Context, bundle cluster.QuorumNodeBundle) error {
	node, err := localOwnershipNode()
	if err != nil {
		return err
	}
	return cluster.ConfigureQuorumNode(ctx, node.NodeID, bundle)
}

func ProvisionLocalQuorumNode(ctx context.Context, command cluster.QuorumProvisionRequest) (cluster.QuorumProvisionResult, error) {
	node, err := localOwnershipNode()
	if err != nil {
		return cluster.QuorumProvisionResult{}, err
	}
	return cluster.ProvisionQuorumNode(ctx, node.NodeID, command), nil
}

func GenerateLocalQuorumRequests(ctx context.Context, request cluster.QuorumKeyRequest) (cluster.QuorumCertificateRequests, error) {
	node, err := localOwnershipNode()
	if err != nil {
		return cluster.QuorumCertificateRequests{}, err
	}
	return cluster.GenerateQuorumRequests(ctx, node.NodeID, request)
}

func localOwnershipNode() (cluster.NodeBoot, error) {
	agentID, err := os.ReadFile("/etc/bbhyper-agent/agent-id")
	if err != nil {
		return cluster.NodeBoot{}, fmt.Errorf("%w: agent identity: %w", ErrVMOwnership, err)
	}
	bootID, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return cluster.NodeBoot{}, fmt.Errorf("%w: boot identity: %w", ErrVMOwnership, err)
	}
	return cluster.NodeBoot{NodeID: strings.TrimSpace(string(agentID)), BootID: strings.TrimSpace(string(bootID))}, nil
}

// AuthorizeVMStartup is called by the privileged systemd startup preflight.
// The launcher consumes a root-owned permit for the same unit invocation and
// definition without access to the quorum client's credentials.
func AuthorizeVMStartup(ctx context.Context, d Definition, directory string) error {
	if !d.Clustered() {
		return authorizeVMStartupCapacity(ctx, d, directory)
	}
	if !d.Incoming.Live {
		if err := checkRolloutDisk(d); err != nil {
			return err
		}
	}
	permit, err := vmOwnershipPermit(d, directory)
	if err != nil {
		return err
	}
	filename := filepath.Join(directory, ownershipPermit)
	if err := os.Remove(filename); err != nil && !os.IsNotExist(err) {
		return err
	}
	if d.Incoming.Live {
		// This invocation is restricted to -S -incoming defer. No resume is
		// authorized until the definition has been adopted by the new owner.
		if err := validateIncoming(ctx, d); err != nil {
			return err
		}
	} else if err := CheckVMOwnership(ctx, d); err != nil {
		return err
	}
	if err := authorizeVMStartupCapacity(ctx, d, directory); err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, ".ownership-")
	if err != nil {
		return err
	}
	defer file.Close()
	defer os.Remove(file.Name())
	if _, err := file.Write(permit[:]); err != nil {
		return err
	}
	if err := file.Chmod(0444); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filename)
}

func checkVMOwnershipPermit(d Definition, directory string) error {
	if !d.Clustered() {
		return nil
	}
	permit, err := vmOwnershipPermit(d, directory)
	if err != nil {
		return err
	}
	fd, err := unix.Open(filepath.Join(directory, ownershipPermit), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return cluster.ErrOwnershipConflict
	}
	file := os.NewFile(uintptr(fd), ownershipPermit)
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil || info.Uid != 0 || info.Mode != unix.S_IFREG|0444 || info.Size != sha256.Size {
		return cluster.ErrOwnershipConflict
	}
	actual, err := io.ReadAll(io.LimitReader(file, sha256.Size+1))
	if err != nil || !bytes.Equal(actual, permit[:]) {
		return cluster.ErrOwnershipConflict
	}
	return nil
}

func vmOwnershipPermit(d Definition, directory string) ([sha256.Size]byte, error) {
	invocation := os.Getenv("INVOCATION_ID")
	if directory != "/run/bbhyper-guest-"+d.ID || !systemdInvocationID.MatchString(invocation) {
		return [sha256.Size]byte{}, cluster.ErrOwnershipConflict
	}
	return sha256.Sum256([]byte(invocation + "/" + d.Revision())), nil
}

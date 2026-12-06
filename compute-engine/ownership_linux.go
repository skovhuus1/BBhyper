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
	"strings"

	"golang.org/x/sys/unix"
	"virtualization-platform/cluster-engine"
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

func CheckVMOwnership(ctx context.Context, d Definition) error {
	if !d.Clustered() {
		return nil
	}
	node, err := localOwnershipNode()
	if err != nil {
		return err
	}
	if err := cluster.AuthorizeNodeClaim(ctx, ownershipDirectory, node, d.Ownership); err != nil {
		return fmt.Errorf("%w: %w", ErrVMOwnership, err)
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

// RegisterVMOwnership protects an existing, stopped VM before registering its
// first owner. Replaying a lost response uses the original definition revision.
func RegisterVMOwnership(ctx context.Context, vmID, clusterID, revision string) (cluster.Claim, error) {
	if os.Geteuid() != 0 || !ValidID(vmID) || !ValidID(clusterID) || !ValidMediaDigest(revision) {
		return cluster.Claim{}, ErrVMOwnership
	}
	node, err := localOwnershipNode()
	if err != nil {
		return cluster.Claim{}, err
	}
	claim := cluster.Claim{VM: cluster.VM{ClusterID: clusterID, ID: vmID}, Owner: node, Generation: 1}
	err = applyVMOwnershipProtection(ctx, VMOwnershipRegistration{Claim: claim, Revision: revision}, func(protect func() error) error {
		return cluster.RegisterHostVMOwnership(ctx, claim, protect)
	})
	if err != nil {
		return cluster.Claim{}, err
	}
	return claim, nil
}

// ProtectVMOwnership prepares the local definition with the host's read-only
// quorum identity. The authenticated management controller publishes ownership.
func ProtectVMOwnership(ctx context.Context, request VMOwnershipRegistration) error {
	if os.Geteuid() != 0 || !request.Valid() {
		return ErrVMOwnership
	}
	node, err := localOwnershipNode()
	if err != nil {
		return err
	}
	if node != request.Claim.Owner {
		return cluster.ErrLiveMigrationSourceBootUnconfirmed
	}
	return applyVMOwnershipProtection(ctx, request, func(protect func() error) error {
		if err := cluster.ConfirmHostVMOwnershipRegistration(ctx, request.Claim); err != nil {
			return err
		}
		return protect()
	})
}

func applyVMOwnershipProtection(ctx context.Context, request VMOwnershipRegistration, authorize func(func() error) error) error {
	claim, revision := request.Claim, request.Revision
	vmID := claim.VM.ID
	return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		current, err := Load(DefinitionsDir, vmID)
		if err != nil {
			return err
		}
		// If power was lost after the definition was protected, the old
		// candidate boot can be replaced only while quorum has no owner.
		if current.Clustered() && (current.Ownership.VM != claim.VM ||
			current.Ownership.Owner.NodeID != claim.Owner.NodeID || current.Ownership.Generation != 1) {
			return ErrVMOwnership
		}
		original := current
		original.Ownership = cluster.Claim{}
		if original.Version == ClusterVersion {
			original.Version = ZFSVolumeVersion
		}
		if original.Revision() != revision && current.Revision() != revision {
			return ErrFailoverDefinition
		}
		if err := checkUnreservedMigrationDestination(ctx, DefinitionsDir, vmID); err != nil {
			return err
		}
		if err := checkNoLiveMigrationDiskReservation(DefinitionsDir, vmID); err != nil {
			return err
		}
		protected := current
		protected.Ownership = claim
		if protected.Version == ZFSVolumeVersion {
			protected.Version = ClusterVersion
		}
		if err := validateFailoverConfiguration(protected); err != nil {
			return err
		}
		if err := verifyFailoverDestination(ctx, protected); err != nil {
			return err
		}
		return authorize(func() error {
			if current.Ownership == claim {
				return SyncDefinitions(DefinitionsDir)
			}
			return CommitEdit(DefinitionsDir, protected)
		})
	})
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
	permit, err := vmOwnershipPermit(d, directory)
	if err != nil {
		return err
	}
	for _, name := range []string{ownershipPermit, incomingVMPermit} {
		if err := os.Remove(filepath.Join(directory, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	var incoming liveMigrationPreparationRecord
	if err := readPrivateJobRecord(DefinitionsDir, incomingMigrationIntentName(d.ID), &incoming); err == nil {
		if incoming.StopInvocation != "" || incoming.StopGroup != "" {
			return ErrLiveMigrationDiscard
		}
		return authorizeIncomingMigration(ctx, d, directory, incoming)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := CheckVMOwnership(ctx, d); err != nil {
		return err
	}
	if err := authorizeVMStartupCapacity(ctx, d, directory); err != nil {
		return err
	}
	return writeVMRuntimePermit(directory, ownershipPermit, permit[:])
}

func writeVMRuntimePermit(directory, name string, permit []byte) error {
	file, err := os.CreateTemp(directory, ".ownership-")
	if err != nil {
		return err
	}
	defer file.Close()
	defer os.Remove(file.Name())
	if _, err := file.Write(permit); err != nil {
		return err
	}
	if err := file.Chmod(0444); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(directory, name))
}

func checkVMOwnershipPermit(d Definition, directory string) error {
	if !d.Clustered() {
		return nil
	}
	permit, err := vmOwnershipPermit(d, directory)
	if err != nil {
		return err
	}
	actual, err := readVMRuntimePermit(directory, ownershipPermit, sha256.Size)
	if err != nil || !bytes.Equal(actual, permit[:]) {
		return cluster.ErrOwnershipConflict
	}
	return nil
}

func readVMRuntimePermit(directory, name string, limit int64) ([]byte, error) {
	fd, err := unix.Open(filepath.Join(directory, name), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil || info.Uid != 0 || info.Mode != unix.S_IFREG|0444 || info.Size <= 0 || info.Size > limit {
		return nil, cluster.ErrOwnershipConflict
	}
	actual, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(actual)) != info.Size {
		return nil, cluster.ErrOwnershipConflict
	}
	return actual, nil
}

func vmOwnershipPermit(d Definition, directory string) ([sha256.Size]byte, error) {
	invocation := os.Getenv("INVOCATION_ID")
	if directory != "/run/bbhyper-guest-"+d.ID || !systemdInvocationID.MatchString(invocation) {
		return [sha256.Size]byte{}, cluster.ErrOwnershipConflict
	}
	return sha256.Sum256([]byte(invocation + "/" + d.Revision())), nil
}

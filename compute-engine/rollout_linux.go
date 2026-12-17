//go:build linux

package compute

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/network-engine"
)

const rolloutAttribute = "trusted.bbhyper.rollout"

// Alternate slots so preparing the next move never invalidates the
// current generation's startup proof, including after a cancelled plan.
func rolloutChallenge(f *os.File, op string, generation uint64, issue bool) (string, error) {
	attribute := fmt.Sprintf("%s.%d", rolloutAttribute, generation%2)
	var nonce [32]byte
	if issue {
		if _, err := rand.Read(nonce[:]); err != nil {
			return "", err
		}
		if err := unix.Fsetxattr(int(f.Fd()), attribute, nonce[:], 0); err != nil {
			return "", err
		}
		if err := f.Sync(); err != nil {
			return "", err
		}
	}
	var observed [32]byte
	n, err := unix.Fgetxattr(int(f.Fd()), attribute, observed[:])
	if err != nil || n != len(observed) || issue && nonce != observed {
		return "", ErrFailoverStorage
	}
	return fmt.Sprintf("%x", sha256.Sum256(append(observed[:], op...))), nil
}

type rolloutFence struct {
	r    RolloutMove
	disk *os.File
}

func (f rolloutFence) Fence(ctx context.Context, m cluster.Handoff) (cluster.FenceProof, error) {
	// Transfer has already revoked new startup permits in quorum. Check systemd
	// again and hold the writer reservation across the quorum commit.
	if m != f.r.Move {
		return cluster.FenceProof{}, ErrFailoverDefinition
	}
	state, err := PowerState(ctx, m.Previous.VM.ID)
	if err != nil || state != "stopped" {
		return cluster.FenceProof{}, ErrPowerState
	}
	if err = lockRolloutWriter(f.disk, f.r.Live); err != nil {
		return cluster.FenceProof{}, err
	}
	if err = f.disk.Sync(); err != nil {
		return cluster.FenceProof{}, err
	}
	challenge, err := rolloutChallenge(f.disk, m.ID, m.Previous.Generation+1, false)
	if err != nil || challenge != f.r.Challenge {
		return cluster.FenceProof{}, ErrFailoverStorage
	}
	return cluster.FenceProof{Handoff: m, Evidence: f.r.evidence()}, nil
}
func (r RolloutMove) evidence() string {
	return fmt.Sprintf("rollout:%t:%s:%s", r.Live, r.Revision, r.Challenge)
}

func ControlRolloutMove(ctx context.Context, r RolloutMove) (RolloutMove, error) {
	return controlMove(ctx, r, false)
}
func controlMove(ctx context.Context, r RolloutMove, replica bool) (RolloutMove, error) {
	if os.Geteuid() != 0 || !r.Valid() {
		return RolloutMove{}, ErrFailoverDefinition
	}
	local, err := localOwnershipNode()
	if err != nil {
		return RolloutMove{}, err
	}
	err = WithDefinitionLock(ctx, ownershipDirectory, true, func() error {
		err := WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
			return r.execute(ctx, local, false, replica, "")
		})
		if err != nil || r.Phase != "activate" && r.Phase != "standby" {
			return err
		}
		// The systemd network-up and run helpers take shared locks during startup.
		return WithDefinitionLock(ctx, DefinitionsDir, false, func() error { return r.execute(ctx, local, true, false, "") })
	})
	return r, err
}

func (r *RolloutMove) execute(ctx context.Context, local cluster.NodeBoot, start, replica bool, checkpoint string) error {
	id := r.VM.ID
	if r.Phase == "prepare" || r.Phase == "standby" || r.Phase == "activate" {
		if err := checkHostAffinity(id); err != nil {
			return err
		}
	}
	d, err := Load(DefinitionsDir, id)
	if err != nil {
		return err
	}
	if !d.Clustered() || d.Ownership.VM != r.VM || d.ZFSVolume.Valid() || d.SystemDiskStorageID != "" || d.Protection.Shutdown ||
		d.AttachedISO() != (ISOAttachment{}) || d.GuestFirmware.NeedsHostSupport() || d.UbuntuAutoinstall && d.FinishedInstallation == (ISOAttachment{}) {
		return ErrFailoverDefinition
	}
	if err = EnsureVMStorageMoveIdle(DefinitionsDir, id); err != nil {
		return err
	}
	for _, a := range d.NetworkAdapters() {
		if a.Connected() && a.Generation == "" {
			return network.ErrGroupChanged
		}
	}
	if err = d.CheckNetworkGroups(network.GroupsDir); err != nil {
		return err
	}
	authority, _, err := vmAuthority(d)
	if err != nil {
		return err
	}
	if authority != ownershipDirectory && (!r.Automatic || !r.Live && r.Phase != "prepare" && r.Phase != "inspect") {
		return ErrFailoverDefinition
	}
	if r.DestinationCluster != "" {
		if local.NodeID == r.Target {
			if authority == ownershipDirectory {
				return ErrFailoverDefinition
			}
			_, resident, e := cluster.FederationPolicy(ownershipDirectory, authority, r.VM)
			if e != nil || resident != r.DestinationCluster {
				return ErrFailoverDefinition
			}
		} else if authority != ownershipDirectory || r.Phase == "release" && !r.Live {
			return ErrFailoverDefinition
		}
	}
	owner, err := cluster.ObserveHostVMOwnership(ctx, authority, r.VM)
	if err != nil {
		return err
	}
	state, err := PowerState(ctx, id)
	if err != nil {
		return err
	}
	layout, err := InspectVMState("/var/lib", id)
	if err != nil || !layout.Disk {
		return ErrFailoverStorage
	}
	fd, err := unix.Open(SystemDiskPath(id), unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	disk := os.NewFile(uintptr(fd), "rollout")
	defer disk.Close()
	info, err := disk.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ErrFailoverStorage
	}
	if r.Phase == "prepare" {
		if local.NodeID != r.Target || owner.Pending != nil || owner.Claim.Owner.NodeID != r.Source || state != "stopped" {
			return ErrFailoverDefinition
		}
		if d.ModernCPU {
			if err := requireModernCPU(); err != nil {
				return err
			}
		}
		if err = d.checkNestedVirtualization(); err != nil {
			return err
		}
		if err = checkHADestinationCapacity(d); err != nil {
			return err
		}
		d.Ownership = owner.Claim
		if err = withVMAdmissionLock(ctx, func() error {
			policy, units, err := readVMAdmissionPolicy(ctx)
			if err != nil || policy.Budget.GuestLimit == (cluster.HAResources{}) {
				return err
			}
			candidate := d
			candidate.Ownership.Generation++
			candidate.Ownership.Owner = local
			return checkVMLaunchBudget(candidate, policy, units, vmAdmissionDirectory, DefinitionsDir)
		}); err != nil {
			return err
		}
		if d.Incoming.Live {
			return ErrFailoverState
		}
		if r.Automatic {
			r.Profile = liveProfile(d)
		}
		r.Revision = rolloutRevision(d)
		r.Move = cluster.Handoff{ID: r.Operation, Previous: owner.Claim, Destination: local}
		r.Phase = "release"
		r.Challenge, err = rolloutChallenge(disk, r.Operation, owner.Claim.Generation+1, true)
		return err
	}
	m := r.Move
	current := d.Ownership
	d.Ownership = m.Previous
	if rolloutRevision(d) != r.Revision {
		return ErrFailoverDefinition
	}
	var fence cluster.Fencer = rolloutFence{*r, disk}
	proofDisk := disk
	if replica {
		if d.DataDisks != (VMDataDisks{}) || d.LinkedTemplate != "" || state != "stopped" || local != m.Previous.Owner || current != m.Previous {
			return ErrFailoverState
		}
		if err = checkRolloutDisk(d); err != nil {
			return err
		}
		header := recoveryQCOW2Header(disk, info.Size())
		if header.Header != "standalone" || header.Dirty || header.Corrupt || header.VirtualBytes != d.SystemDiskBytes() {
			return ErrFailoverStorage
		}
		remote, e := openReplicaFence(*r, disk, d.SystemDiskBytes())
		if e != nil {
			return e
		}
		defer remote.close()
		proofDisk = remote.disk
		fence = remote
	}
	challenge, err := rolloutChallenge(proofDisk, r.Operation, m.Previous.Generation+1, false)
	if err != nil || challenge != r.Challenge {
		return ErrFailoverStorage
	}
	completed := owner.Pending == nil && owner.Fenced != nil && owner.Fenced.Handoff == m && owner.Fenced.Evidence == r.evidence() && owner.Claim.Owner == m.Destination
	if r.Phase == "standby" {
		return r.standby(ctx, d, local, state, completed, start)
	}
	if r.Phase == "inspect" {
		if local != m.Previous.Owner || current != m.Previous || state != "running" {
			return ErrFailoverDefinition
		}
		r.Live = r.Automatic && r.Profile != "" && liveProfile(d) == r.Profile && liveRuntime(ctx, d)
		return CheckVMOwnership(ctx, d)
	}
	if r.Phase == "release" {
		if local != m.Previous.Owner || current != m.Previous {
			return ErrFailoverDefinition
		}
		if completed && state == "stopped" {
			return nil
		}
		if owner.Claim != current || owner.Pending != nil && *owner.Pending != m {
			return cluster.ErrOwnershipConflict
		}
		if r.Live {
			if state != "stopped" {
				if err = finishLiveSource(ctx, id, state); err != nil {
					return err
				}
			}
		} else if state == "running" {
			if err = CheckVMOwnership(ctx, d); err != nil {
				return err
			}
			if _, err = changePower(ctx, id, PowerShutdown); err != nil {
				return err
			}
		} else if state != "stopped" {
			return ErrPowerState
		}
		return cluster.TransferForUpdate(ctx, authority, local, m, fence)
	}
	if !completed || local != m.Destination {
		return cluster.ErrOwnershipConflict
	}
	if err = cluster.AuthorizeNodeClaim(ctx, authority, local, owner.Claim); err != nil {
		return err
	}
	if current == owner.Claim && (d.RolloutDisk != r.Challenge || d.RolloutOperation != r.Operation) {
		return ErrFailoverStorage
	}
	if current == owner.Claim && state == "running" && checkpoint == "" {
		return nil
	}
	if r.Live && r.Phase == "activate" {
		return r.activateIncoming(ctx, d, owner.Claim, current, state, start)
	}
	if state != "stopped" || r.Phase == "verify" {
		return ErrPowerState
	}
	if err = checkHADestinationCapacity(d); err != nil {
		return err
	}
	d.Ownership = owner.Claim
	d.RolloutDisk = r.Challenge
	d.RolloutOperation = r.Operation
	if checkpoint != "" {
		if d.DataDisks != (VMDataDisks{}) || d.LinkedTemplate != "" || d.Reservation.CPUs != "" || HasPCIReservation(id) {
			return ErrFailoverDefinition
		}
		tag, e := runtimeTag(d, checkpoint)
		if e != nil {
			return e
		}
		if e = checkpointIntent(checkpointGate(id), tag, "arm"); e != nil {
			return e
		}
	}
	if current != owner.Claim {
		if start {
			return ErrFailoverDefinition
		}
		if err = CommitEdit(DefinitionsDir, d); err != nil {
			return err
		}
	}
	if !start {
		return nil
	}
	_, err = changePower(ctx, id, PowerStart)
	return err
}

func rolloutRevision(d Definition) string {
	if d.Clustered() {
		_, home, err := vmAuthority(d)
		if err != nil {
			return ""
		}
		d = home
	}
	d.Incoming = RolloutMove{}
	d.RolloutDisk, d.RolloutOperation = "", ""
	return d.Revision()
}

func checkRolloutDisk(d Definition) error {
	if HasPCIReservation(d.ID) {
		return errPCIReservation
	}
	if d.RolloutDisk == "" {
		return nil
	}
	layout, err := InspectVMState("/var/lib", d.ID)
	if err != nil || !layout.Disk {
		return ErrFailoverStorage
	}
	fd, err := unix.Open(SystemDiskPath(d.ID), unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return ErrFailoverStorage
	}
	disk := os.NewFile(uintptr(fd), "rollout")
	defer disk.Close()
	proof, err := rolloutChallenge(disk, d.RolloutOperation, d.Ownership.Generation, false)
	if err != nil || proof != d.RolloutDisk {
		return ErrFailoverStorage
	}
	return nil
}

// Cold handoffs require the entire file. During pre-copy, both QEMUs
// legitimately keep their own block-layer locks on the shared image. Use
// a separate byte beyond the maximum supported disk size for BBHyper's
// writer reservation. The VM service holds this open description until exit.
func lockRolloutWriter(file *os.File, live bool) error {
	l := unix.Flock_t{Type: unix.F_WRLCK}
	if live {
		l.Start = 1 << 62
		l.Len = 1
	}
	return unix.FcntlFlock(file.Fd(), unix.F_OFD_SETLK, &l)
}

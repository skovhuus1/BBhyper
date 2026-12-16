package compute

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"virtualization-platform/cluster-engine"
)

// Matching QEMU builds and a fixed layout are mandatory. By default also
// require identical physical CPUs. A shared baseline is opt-in on both hosts.
func liveProfile(d Definition) string {
	if d.DiskLimits != (DiskLimits{}) || d.MemoryBalloon.TargetMiB != 0 || d.NestedVirtualization || d.MemoryHotplug.CapacityMiB != 0 || d.CPUHotplugCapacity != 0 || d.NetworkHotplug || d.CloudInit != (CloudInit{}) {
		return ""
	}
	cpu, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	values := map[string]string{}
	for _, line := range strings.Split(strings.SplitN(string(cpu), "\n\n", 2)[0], "\n") {
		key, value, _ := strings.Cut(line, ":")
		values[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	hash := sha256.New()
	keys := []string{"vendor_id", "cpu family", "model", "stepping", "flags"}
	profile, readErr := os.ReadFile("/etc/bbhyper/migration-cpu")
	if readErr == nil {
		if strings.TrimSpace(string(profile)) != "qemu64-v1" || checkCPUFeatures(string(cpu), d.ModernCPU) != nil {
			return ""
		}
		fmt.Fprintln(hash, "qemu64-v1", d.ModernCPU)
		keys = []string{"vendor_id", "cpu family"}
	} else if !os.IsNotExist(readErr) {
		return ""
	}
	for _, key := range keys {
		if values[key] == "" {
			return ""
		}
		fmt.Fprintln(hash, values[key])
	}
	if kvm, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0); err == nil {
		_ = kvm.Close()
		fmt.Fprintln(hash, "kvm")
	} else {
		fmt.Fprintln(hash, "tcg")
	}
	file, err := os.Open(QEMU)
	if err != nil {
		return ""
	}
	defer file.Close()
	if _, err = io.Copy(hash, file); err != nil {
		return ""
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func liveRuntime(ctx context.Context, d Definition) bool {
	if err := claimLiveWriter(ctx, SocketPath(d.ID), SystemDiskPath(d.ID), d.ID); err != nil {
		return false
	}
	var version struct {
		QEMU struct{ Major, Minor, Micro int }
	}
	var machine struct{ Enabled bool }
	err := withMonitor(ctx, SocketPath(d.ID), func(m *qmp) error {
		if err := m.call("query-version", &version); err != nil {
			return err
		}
		return m.call("query-kvm", &machine)
	})
	if err != nil {
		return false
	}
	out, err := exec.CommandContext(ctx, QEMU, "--version").Output()
	if err != nil || !strings.Contains(string(out), fmt.Sprintf("version %d.%d.%d", version.QEMU.Major, version.QEMU.Minor, version.QEMU.Micro)) {
		return false
	}
	kvm, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err == nil {
		_ = kvm.Close()
	}
	return machine.Enabled == (err == nil)
}

func validateIncoming(ctx context.Context, d Definition) error {
	r := d.Incoming
	local, err := localOwnershipNode()
	if err != nil || !r.Valid() || local != r.Move.Destination || r.Revision != rolloutRevision(d) || liveProfile(d) != r.Profile {
		return ErrFailoverDefinition
	}
	authority, _, err := vmAuthority(d)
	if err != nil {
		return err
	}
	owner, err := cluster.ObserveHostVMOwnership(ctx, authority, r.VM)
	if err != nil || owner.Pending != nil || owner.Claim != r.Move.Previous {
		return cluster.ErrOwnershipConflict
	}
	d.RolloutDisk, d.RolloutOperation = r.Challenge, r.Operation
	d.Ownership.Generation++
	return checkRolloutDisk(d)
}

func (r *RolloutMove) standby(ctx context.Context, d Definition, local cluster.NodeBoot, state string, completed, start bool) error {
	if local != r.Move.Destination {
		return ErrFailoverDefinition
	}
	if completed && state == "running" {
		r.Received = true
		return nil
	}
	if state == "paused" {
		if d.Incoming.Operation != r.Operation && !completed {
			return ErrFailoverDefinition
		}
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := migrationFinished(probe, SocketPath(d.ID), true); err != nil {
			return err
		}
		r.Received = true
		return nil
	}
	if completed || r.Received {
		return ErrPowerState
	}
	if d.Incoming.Live && d.Incoming != *r {
		return ErrFailoverDefinition
	}
	if state == "inmigrate" && d.Incoming == *r {
		return nil
	}
	if state != "stopped" {
		return ErrPowerState
	}
	if start {
		if d.Incoming != *r {
			return ErrFailoverDefinition
		}
		return Start(ctx, d.ID)
	}
	d.RolloutDisk, d.RolloutOperation = "", ""
	d.Incoming = *r
	if err := validateIncoming(ctx, d); err != nil {
		return err
	}
	return CommitEdit(DefinitionsDir, d)
}

func finishLiveSource(ctx context.Context, id, state string) error {
	if state != "postmigrate" {
		return ErrPowerState
	}
	if err := migrationFinished(ctx, SocketPath(id), false); err != nil {
		return err
	}
	// Only the already migrated, non-running process may exit here.
	if err := withMonitor(ctx, SocketPath(id), func(m *qmp) error {
		var status Status
		if err := m.call("query-status", &status); err != nil || status.State != "postmigrate" {
			return ErrPowerState
		}
		return m.call("quit", nil)
	}); err != nil {
		return err
	}
	for {
		if state, err := PowerState(ctx, id); err == nil && state == "stopped" {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (r RolloutMove) activateIncoming(ctx context.Context, d Definition, claim, current cluster.Claim, state string, start bool) error {
	if state != "paused" {
		return ErrPowerState
	}
	if err := migrationFinished(ctx, SocketPath(d.ID), true); err != nil {
		return err
	}
	if current != claim {
		if start || d.Incoming.Operation != r.Operation {
			return ErrFailoverDefinition
		}
		d.Incoming = RolloutMove{}
		d.Ownership = claim
		d.RolloutDisk, d.RolloutOperation = r.Challenge, r.Operation
		return CommitEdit(DefinitionsDir, d)
	}
	if !start {
		return nil
	}
	d.Ownership = claim
	if err := CheckVMOwnership(ctx, d); err != nil {
		return err
	}
	if err := claimLiveWriter(ctx, SocketPath(d.ID), SystemDiskPath(d.ID), d.ID); err != nil {
		return err
	}
	return Apply(ctx, SocketPath(d.ID), "resume")
}

// StreamRollout is only callable by the mutually authenticated update path.
func StreamRollout(ctx context.Context, r RolloutMove, input io.Reader, output io.Writer) error {
	if !r.Valid() || r.Phase != "stream" || !r.Live || (input == nil) == (output == nil) {
		return ErrFailoverDefinition
	}
	return WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		d, err := Load(DefinitionsDir, r.VM.ID)
		if err != nil || d.Ownership != r.Move.Previous || rolloutRevision(d) != r.Revision {
			return ErrFailoverDefinition
		}
		if input != nil {
			r.Phase = "standby"
			if d.Incoming != r {
				return ErrFailoverDefinition
			}
			if err = validateIncoming(ctx, d); err != nil {
				return err
			}
		} else {
			if err = CheckVMOwnership(ctx, d); err != nil {
				return err
			}
			if err := claimLiveWriter(ctx, SocketPath(d.ID), SystemDiskPath(d.ID), d.ID); err != nil {
				return err
			}
			if liveProfile(d) != r.Profile || !liveRuntime(ctx, d) {
				return ErrFailoverDefinition
			}
		}
		return copyMigration(ctx, SocketPath(d.ID), input, output)
	})
}

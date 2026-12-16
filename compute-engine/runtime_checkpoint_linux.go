package compute

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"virtualization-platform/cluster-engine"
)

// A persistent intent keeps even a restarted supervisor paused. Do not hold
// the definition lock during systemd start: network-up needs it as well.
func checkpointTakeover(ctx context.Context, vm, operation string) error {
	if err := RuntimeCheckpoint(ctx, vm, operation, "arm"); err != nil {
		return err
	}
	if err := startVMService(ctx, vm, true); err != nil {
		return err
	}
	return RuntimeCheckpoint(ctx, vm, operation, "load-armed")
}

func checkpointIntent(path, tag, action string) error {
	if action == "arm" {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		f, err := os.CreateTemp(filepath.Dir(path), ".intent-")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, e := f.WriteString(tag)
		if err = errors.Join(e, f.Sync(), f.Close()); err != nil {
			return err
		}
		err = os.Link(f.Name(), path)
		if err == nil {
			return syncCheckpointDir(path)
		}
		if !os.IsExist(err) {
			return err
		}
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != tag {
		return ErrFailoverState
	}
	if action == "cancel" {
		if err = os.Remove(path); err != nil {
			return err
		}
		return syncCheckpointDir(path)
	}
	return nil
}

func syncCheckpointDir(path string) error {
	dir, e := os.Open(filepath.Dir(path))
	if e != nil {
		return e
	}
	defer dir.Close()
	return dir.Sync()
}

// This is an explicit, point-in-time checkpoint. A restore always leaves
// CPUs paused pending an independent owner check and administrator resume.
func RuntimeCheckpoint(ctx context.Context, vm, operation, action string) error {
	if !ValidID(vm) || !ValidID(operation) || os.Geteuid() != 0 {
		return ErrFailoverDefinition
	}
	if action == "takeover" {
		return checkpointTakeover(ctx, vm, operation)
	}
	return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		d, e := Load(DefinitionsDir, vm)
		if e != nil {
			return e
		}
		if d.Reservation.CPUs != "" || !d.Clustered() || d.ZFSVolume.Valid() || d.SystemDiskStorageID != "" || d.Incoming.Live || d.DataDisks != (VMDataDisks{}) || d.LinkedTemplate != "" || d.GuestFirmware.NeedsHostSupport() || d.AttachedISO() != (ISOAttachment{}) || HasPCIReservation(vm) {
			return ErrFailoverDefinition
		}
		if e = CheckVMOwnership(ctx, d); e != nil {
			return e
		}
		if e = EnsureVMStorageMoveIdle(DefinitionsDir, vm); e != nil {
			return e
		}
		if e = checkRolloutDisk(d); e != nil {
			return e
		}
		socket := SocketPath(vm)
		tag, e := runtimeTag(d, operation)
		if e != nil {
			return e
		}
		path := checkpointGate(vm)
		if action == "arm" || action == "cancel" {
			state, err := PowerState(ctx, vm)
			if err != nil || state != "stopped" && state != "failed" {
				return ErrFailoverState
			}
			return checkpointIntent(path, tag, action)
		}
		armed, e := checkpointPending(vm)
		if e != nil || armed != (action == "load-armed") {
			return ErrFailoverState
		}
		if armed {
			if e = checkpointIntent(path, tag, action); e != nil {
				return e
			}
			action = "restore"
		}
		if e = claimLiveWriter(ctx, socket, SystemDiskPath(vm), vm); e != nil {
			return e
		}
		if e = runPublishedCheckpoint(ctx, d, socket, tag, action); e != nil {
			return e
		}
		if e = CheckVMOwnership(ctx, d); e != nil {
			return e
		}
		if armed {
			if e = recordLoadedCheckpoint(ctx, vm); e != nil {
				return e
			}
			return checkpointIntent(path, tag, "cancel")
		}
		return nil
	})
}

// Commit the new slot only after QEMU confirms the complete snapshot.
// A crash while replacing the inactive slot cannot publish it as current.
func runPublishedCheckpoint(ctx context.Context, d Definition, socket, tag, action string) error {
	fd, e := unix.Open(SystemDiskPath(d.ID), unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if e != nil {
		return e
	}
	file := os.NewFile(uintptr(fd), "checkpoint")
	defer file.Close()
	attr := "trusted.bbhyper.ft." + tag[7:]
	var slot [1]byte
	n, e := unix.Fgetxattr(fd, attr, slot[:])
	published := e == nil
	if published && (n != 1 || slot[0] > 1) || !published && !errors.Is(e, unix.ENODATA) {
		return ErrFailoverStorage
	}
	if !published && action != "rotate" {
		return runtimeCheckpoint(ctx, socket, tag, action)
	}
	name := func(i byte) string { return fmt.Sprintf("bbh-ft-%x", sha256.Sum256(append([]byte(tag), i))) }
	switch action {
	case "restore":
		return runtimeCheckpoint(ctx, socket, name(slot[0]), "restore")
	case "rotate":
		if !published {
			if e = runtimeCheckpoint(ctx, socket, tag, "unused"); e != nil {
				return e
			}
		}
		next := slot[0] ^ 1
		if e = runtimeCheckpoint(ctx, socket, name(next), "prune"); e != nil {
			return e
		}
		if e = runtimeCheckpoint(ctx, socket, name(next), "save"); e != nil {
			return e
		}
		if e = file.Sync(); e != nil {
			return e
		}
		if e = CheckVMOwnership(ctx, d); e != nil {
			return e
		}
		if e = unix.Fsetxattr(fd, attr, []byte{next}, 0); e != nil {
			return e
		}
	case "forget":
		for _, i := range []byte{slot[0] ^ 1, slot[0]} {
			if e = runtimeCheckpoint(ctx, socket, name(i), "prune"); e != nil {
				return e
			}
		}
		if e = unix.Fremovexattr(fd, attr); e != nil {
			return e
		}
	default:
		return ErrFailoverState
	}
	return file.Sync()
}

func runtimeCheckpoint(ctx context.Context, socket, tag, action string) error {
	if len(tag) != 71 || tag[:7] != "bbh-ft-" || !ValidMediaDigest(tag[7:]) {
		return ErrFailoverDefinition
	}
	work, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	m, closeMonitor, e := openMonitor(work, socket)
	if e != nil {
		return e
	}
	defer closeMonitor()
	if e = m.call("qmp_capabilities", nil); e != nil {
		return e
	}
	if e = ensureNoBlockJobs(m); e != nil {
		return e
	}
	var state Status
	if e = m.call("query-status", &state); e != nil {
		return e
	}
	disk, e := qmpSystemDisk(m)
	if e != nil || disk.Image.Format != "qcow2" || disk.Name != systemDiskNode || disk.Image.Backing != nil {
		return ErrFailoverStorage
	}
	snap := findGuestFilesystemSnapshot(disk, tag)
	var command string
	switch action {
	case "unused":
		if snap.ID != "" || !state.Running {
			return ErrFailoverState
		}
		return nil
	case "save":
		if !state.Running || snap.ID != "" {
			return ErrFailoverState
		}
		command = "savevm "
	case "restore":
		if state.Running || state.State != "paused" && state.State != "prelaunch" || snap.ID == "" {
			return ErrFailoverState
		}
		command = "loadvm "
	case "prune", "forget":
		if snap.ID == "" && action == "prune" {
			return nil
		}
		if snap.ID == "" {
			return ErrFailoverState
		}
		command = "delvm "
	default:
		return ErrFailoverDefinition
	}
	var result string
	if e = m.callWith("human-monitor-command", map[string]string{"command-line": command + tag}, &result); e != nil {
		return e
	}
	if result != "" {
		return errors.New("QEMU rejected the execution checkpoint")
	}
	disk, e = qmpSystemDisk(m)
	if e != nil || (findGuestFilesystemSnapshot(disk, tag).ID != "") != (action != "forget" && action != "prune") {
		return ErrFailoverStorage
	}
	var after Status
	if e = m.call("query-status", &after); e != nil {
		return e
	}
	if after.Running != state.Running {
		return ErrFailoverState
	}
	return nil
}

func runtimeTag(d Definition, operation string) (string, error) {
	profile := liveProfile(d)
	if profile == "" {
		return "", ErrFailoverDefinition
	}
	_, home, e := vmAuthority(d)
	if e != nil {
		return "", e
	}
	home.Ownership = cluster.Claim{}
	home.RolloutDisk, home.RolloutOperation = "", ""
	return fmt.Sprintf("bbh-ft-%x", sha256.Sum256([]byte(home.Revision()+profile+operation))), nil
}

// Accept an already fenced, non-live handoff. The normal activation path
// would boot the guest and could touch disk before restoring its memory.
func ReceiveCheckpoint(ctx context.Context, r RolloutMove, op string) error {
	if os.Geteuid() != 0 || !r.Valid() || !ValidID(op) || r.Phase != "activate" || r.Live || r.Automatic || r.DestinationCluster != "" {
		return ErrFailoverDefinition
	}
	local, e := localOwnershipNode()
	if e != nil {
		return e
	}
	return WithDefinitionLock(ctx, ownershipDirectory, true, func() error {
		e := WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
			return r.execute(ctx, local, false, false, op)
		})
		if e != nil {
			return e
		}
		return checkpointTakeover(ctx, r.VM.ID, op)
	})
}

// QEMU may report prelaunch after a successful loadvm on a fresh -S
// process. Never permit resume for other prelaunch instances, including a
// new process that reused the same VM UUID or monitor path.
const loadedCheckpoints = "/run/bbhyper-checkpoint-ready"

func checkpointInvocation(ctx context.Context, id string) (string, error) {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, e := exec.CommandContext(probe, "/usr/bin/systemctl", "show", "-p", "InvocationID", "--value", "bbhyper-vm@"+id+".service").Output()
	inv := strings.TrimSpace(string(raw))
	if e != nil || !systemdInvocationID.MatchString(inv) {
		return "", ErrFailoverState
	}
	return inv, nil
}

func recordLoadedCheckpoint(ctx context.Context, id string) error {
	inv, e := checkpointInvocation(ctx, id)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(loadedCheckpoints, 0700); e != nil {
		return e
	}
	return os.WriteFile(filepath.Join(loadedCheckpoints, id), []byte(inv), 0600)
}

func loadedCheckpoint(ctx context.Context, socket string) bool {
	id := strings.TrimPrefix(filepath.Base(filepath.Dir(socket)), "bbhyper-guest-")
	if !ValidID(id) || SocketPath(id) != socket {
		return false
	}
	raw, e := os.ReadFile(filepath.Join(loadedCheckpoints, id))
	if e != nil {
		return false
	}
	if pending, e := checkpointPending(id); e != nil || pending {
		return false
	}
	inv, e := checkpointInvocation(ctx, id)
	return e == nil && inv == string(raw)
}

package compute

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"time"
	"virtualization-platform/cluster-engine"
)

// This is an explicit, point-in-time checkpoint. A restore always leaves
// CPUs paused pending an independent owner check and administrator resume.
func RuntimeCheckpoint(ctx context.Context, vm, operation, action string) error {
	if !ValidID(vm) || !ValidID(operation) || os.Geteuid() != 0 {
		return ErrFailoverDefinition
	}
	return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		d, e := Load(DefinitionsDir, vm)
		if e != nil {
			return e
		}
		if !d.Clustered() || d.ZFSVolume.Valid() || d.SystemDiskStorageID != "" || d.Incoming.Live || d.DataDisks != (VMDataDisks{}) || d.LinkedTemplate != "" || d.GuestFirmware.NeedsHostSupport() || d.AttachedISO() != (ISOAttachment{}) || HasPCIReservation(vm) {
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
		if e = claimLiveWriter(ctx, socket, SystemDiskPath(vm), vm); e != nil {
			return e
		}
		profile := liveProfile(d)
		if profile == "" {
			return ErrFailoverDefinition
		}
		_, home, e := vmAuthority(d)
		if e != nil {
			return e
		}
		home.Ownership = cluster.Claim{}
		home.RolloutDisk, home.RolloutOperation = "", ""
		tag := fmt.Sprintf("bbh-ft-%x", sha256.Sum256([]byte(home.Revision()+profile+operation)))
		if e = runtimeCheckpoint(ctx, socket, tag, action); e != nil {
			return e
		}
		return CheckVMOwnership(ctx, d)
	})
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
	case "forget":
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
	if e != nil || (findGuestFilesystemSnapshot(disk, tag).ID != "") != (action != "forget") {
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

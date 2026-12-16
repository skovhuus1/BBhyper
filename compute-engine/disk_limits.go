package compute

import (
	"context"
	"errors"
	"os"
	"time"
)

// QEMU caps each value in its throttle configuration at 10^15.
const MaxDiskLimit = 1_000_000_000_000_000
const systemDiskThrottleGroup = "bbhyper-disk0"

var (
	ErrDiskLimitsUnsupported = errors.New("the VM cannot apply limits to this system disk")
	ErrDiskLimitsTransition  = errors.New("the VM is in transition")
)

// A zero value disables the corresponding limit.
type DiskLimits struct {
	ReadBytesPerSecond  uint64 `json:"readBytesPerSecond"`
	WriteBytesPerSecond uint64 `json:"writeBytesPerSecond"`
	ReadIOPS            uint64 `json:"readIops"`
	WriteIOPS           uint64 `json:"writeIops"`
}

func (l DiskLimits) Valid() bool {
	return l.ReadBytesPerSecond <= MaxDiskLimit && l.WriteBytesPerSecond <= MaxDiskLimit &&
		l.ReadIOPS <= MaxDiskLimit && l.WriteIOPS <= MaxDiskLimit
}

type diskThrottle struct {
	ReadBytesPerSecond  uint64 `json:"bps_rd"`
	WriteBytesPerSecond uint64 `json:"bps_wr"`
	ReadIOPS            uint64 `json:"iops_rd"`
	WriteIOPS           uint64 `json:"iops_wr"`
	TotalBytesPerSecond uint64 `json:"bps"`
	TotalIOPS           uint64 `json:"iops"`
	Group               string `json:"group,omitempty"`
}

func throttleFor(limits DiskLimits) diskThrottle {
	throttle := diskThrottle{
		ReadBytesPerSecond: limits.ReadBytesPerSecond, WriteBytesPerSecond: limits.WriteBytesPerSecond,
		ReadIOPS: limits.ReadIOPS, WriteIOPS: limits.WriteIOPS,
	}
	if limits != (DiskLimits{}) {
		throttle.Group = systemDiskThrottleGroup
	}
	return throttle
}

// SetSystemDiskLimits is called with the exclusive definition lock. A stopped
// VM will apply its saved limits before running guest code on the next start.
func SetSystemDiskLimits(ctx context.Context, d Definition, limits DiskLimits) error {
	if !limits.Valid() || (d.UbuntuAutoinstall && d.FinishedInstallation == (ISOAttachment{})) {
		return ErrDiskLimitsUnsupported
	}
	state, err := PowerState(ctx, d.ID)
	if err != nil {
		return err
	}
	switch state {
	case "stopped", "failed":
		return nil
	case "running", "paused":
		disk := d.systemDiskLocation(SystemDiskPath(d.ID))
		return setLiveDiskLimits(ctx, SocketPath(d.ID), disk, limits, false)
	default:
		return ErrDiskLimitsTransition
	}
}

func setLiveDiskLimits(ctx context.Context, socket string, disk systemDiskLocation, limits DiskLimits, beforeBoot bool) error {
	return withMonitor(ctx, socket, func(monitor *qmp) error {
		var status Status
		if err := monitor.call("query-status", &status); err != nil {
			return err
		}
		if beforeBoot {
			if status.State != "prelaunch" || status.Running {
				return ErrDiskLimitsTransition
			}
		} else if status.State != "running" && status.State != "paused" {
			return ErrDiskLimitsTransition
		}
		device, medium, err := managedSystemDisk(monitor, disk)
		if errors.Is(err, errSystemDiskUnmatched) {
			return ErrDiskLimitsUnsupported
		}
		if err != nil {
			return err
		}
		target := throttleFor(limits)
		if medium.diskThrottle != target {
			arguments := struct {
				ID string `json:"id"`
				diskThrottle
			}{device, target}
			if err := monitor.callWith("block_set_io_throttle", arguments, nil); err != nil {
				return err
			}
			deviceAfter, medium, err := managedSystemDisk(monitor, disk)
			if err != nil {
				return err
			}
			if deviceAfter != device || medium.diskThrottle != target {
				return errors.New("QEMU did not confirm the requested disk I/O limits")
			}
		}
		if beforeBoot {
			return monitor.call("cont", nil)
		}
		return nil
	})
}

func runWithVMSettings(ctx context.Context, args []string, socket string, disk systemDiskLocation, vm Definition, files ...*os.File) error {
	guest, stopGuest := context.WithCancel(ctx)
	defer stopGuest()
	configureBeforeBoot := vm.Reservation.CPUs != "" || vm.DiskLimits != (DiskLimits{}) || vm.MemoryBalloon.TargetMiB != 0
	if configureBeforeBoot && vm.Incoming.Live {
		return ErrFailoverState
	}
	if configureBeforeBoot {
		args = append(args, "-S")
	}
	command, err := startQEMU(guest, args, files...)
	for _, file := range files {
		file.Close()
	}
	if err != nil {
		return err
	}
	if !configureBeforeBoot {
		return command.Wait()
	}
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Lstat(socket); err == nil {
			if err := applyVMSettingsBeforeBoot(startup, socket, disk, vm); err != nil {
				stopGuest()
				<-exited
				return err
			}
			return <-exited
		}
		select {
		case err := <-exited:
			if err != nil {
				return err
			}
			return errors.New("QEMU exited before the runtime settings could be applied")
		case <-startup.Done():
			stopGuest()
			<-exited
			return startup.Err()
		case <-ticker.C:
		}
	}
}

func applyVMSettingsBeforeBoot(ctx context.Context, socket string, disk systemDiskLocation, vm Definition) error {
	if err := pinThreads(ctx, socket, vm.Reservation); err != nil {
		return err
	}
	if target := vm.MemoryBalloon.TargetMiB; target != 0 {
		if err := requestMemoryTarget(ctx, socket, target); err != nil {
			return err
		}
	}
	if vm.DiskLimits != (DiskLimits{}) {
		return setLiveDiskLimits(ctx, socket, disk, vm.DiskLimits, true)
	}
	return Apply(ctx, socket, "resume")
}

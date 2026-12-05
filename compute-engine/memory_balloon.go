package compute

import (
	"context"
	"errors"
	"time"
)

type MemoryBalloon struct {
	MinimumMiB uint64 `json:"minimumMiB"`
	TargetMiB  uint64 `json:"targetMiB,omitempty"`
}

func (b MemoryBalloon) Valid(maximum uint64) bool {
	if b.MinimumMiB == 0 {
		return b.TargetMiB == 0
	}
	return b.MinimumMiB <= maximum && (b.TargetMiB == 0 || b.Accepts(b.TargetMiB, maximum))
}

func (b MemoryBalloon) Accepts(target, maximum uint64) bool {
	return b.MinimumMiB != 0 && b.MinimumMiB <= target && target <= maximum
}

func (b MemoryBalloon) Target(maximum uint64) uint64 {
	if b.TargetMiB == 0 {
		return maximum
	}
	return b.TargetMiB
}

var (
	ErrMemoryBalloonUnavailable = errors.New("QEMU does not expose a memory balloon for this guest")
	ErrMemoryBalloonPending     = errors.New("the guest did not confirm the requested memory allocation")
)

// ReadVMMemory returns the allocation witnessed by QEMU, in bytes.
func ReadVMMemory(ctx context.Context, socket string) (uint64, error) {
	var actual uint64
	err := withMonitor(ctx, socket, func(monitor *qmp) error {
		var err error
		actual, err = queryMemoryBalloon(monitor)
		return err
	})
	return actual, err
}

func queryMemoryBalloon(monitor *qmp) (uint64, error) {
	var value struct {
		Actual uint64 `json:"actual"`
	}
	err := monitor.call("query-balloon", &value)
	return value.Actual, err
}

func requestMemoryTarget(ctx context.Context, socket string, targetMiB uint64) error {
	return withMonitor(ctx, socket, func(monitor *qmp) error {
		return monitor.callWith("balloon", struct {
			Bytes uint64 `json:"value"`
		}{targetMiB << 20}, nil)
	})
}

func ApplyVMMemoryTarget(ctx context.Context, vm Definition) error {
	return applyMemoryTarget(ctx, SocketPath(vm.ID), vm)
}

func applyMemoryTarget(ctx context.Context, socket string, vm Definition) error {
	if vm.MemoryBalloon.MinimumMiB == 0 || !vm.MemoryBalloon.Valid(vm.MemoryMiB) {
		return ErrMemoryBalloonUnavailable
	}
	target := vm.MemoryBalloon.Target(vm.MemoryMiB)
	if err := requestMemoryTarget(ctx, socket, target); err != nil {
		return errors.Join(ErrMemoryBalloonUnavailable, err)
	}
	deadline, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		actual, err := ReadVMMemory(deadline, socket)
		if err == nil && actual == target<<20 {
			return nil
		}
		select {
		case <-deadline.Done():
			return errors.Join(ErrMemoryBalloonPending, ctx.Err())
		case <-ticker.C:
		}
	}
}

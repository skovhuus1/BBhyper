package compute

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
)

func pinThreads(ctx context.Context, socket string, r Reservation) error {
	cpus, err := numberList(r.CPUs)
	if err != nil || len(cpus) == 0 {
		return err
	}
	var threads []struct {
		Index int `json:"cpu-index"`
		TID   int `json:"thread-id"`
	}
	if err = withMonitor(ctx, socket, func(m *qmp) error { return m.call("query-cpus-fast", &threads) }); err != nil {
		return err
	}
	if len(threads) != len(cpus) {
		return errors.New("missing CPU threads")
	}
	seen, indices := map[int]bool{}, map[int]bool{}
	for _, thread := range threads {
		if thread.TID <= 0 || seen[thread.TID] || indices[thread.Index] || thread.Index < 0 || thread.Index >= len(cpus) {
			return errors.New("invalid or shared vCPU thread")
		}
		seen[thread.TID] = true
		indices[thread.Index] = true
		var wanted, actual unix.CPUSet
		wanted.Set(cpus[thread.Index])
		if err = unix.SchedSetaffinity(thread.TID, &wanted); err != nil {
			return err
		}
		if err = unix.SchedGetaffinity(thread.TID, &actual); err != nil {
			return err
		}
		if actual != wanted {
			return fmt.Errorf("affinity mismatch on CPU %d", thread.Index)
		}
	}
	return nil
}

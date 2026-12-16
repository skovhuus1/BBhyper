package backup

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

type repositoryLimits struct {
	Jobs     int    `json:"jobs"`
	Bytes    uint64 `json:"bytes"`
	Ops      uint64 `json:"ops"`
	JobBytes uint64 `json:"job_bytes"`
	JobOps   uint64 `json:"job_ops"`
}

type limitKey struct{}
type repositoryMeter struct {
	mu          sync.Mutex
	limits      repositoryLimits
	state, slot *os.File
	local       int64
}

// Acquire both ends in UUID order. A lock belongs to a file description,
// so a killed worker cannot leave an occupied slot after restart.
func WithRepositoryLimits(ctx context.Context, ids ...string) (context.Context, func(), error) {
	return acquireLimits(ctx, "/etc/bbhyper/backup-limits", "/run/bbhyper-backup-limits", ids...)
}
func acquireLimits(ctx context.Context, config, work string, ids ...string) (context.Context, func(), error) {
	var meters []*repositoryMeter
	release := func() {
		for _, m := range meters {
			if m.slot != nil {
				m.slot.Close()
			}
			m.state.Close()
		}
	}
	ok := false
	defer func() {
		if !ok {
			release()
		}
	}()
	ids = slices.Clone(ids)
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		if !ValidID(id) {
			return ctx, nil, ErrManagedRepository
		}
		path := filepath.Join(config, id+".json")
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return ctx, nil, err
		}
		var l repositoryLimits
		if json.Unmarshal(data, &l) != nil || l.Jobs < 1 || l.Jobs > 256 || min(l.Bytes, l.Ops, l.JobBytes, l.JobOps) == 0 {
			return ctx, nil, fmt.Errorf("invalid backup limits for %s", id)
		}
		dir := filepath.Join(work, id)
		if err = os.MkdirAll(dir, 0700); err != nil {
			return ctx, nil, err
		}
		open := func(s string) (*os.File, error) {
			return os.OpenFile(filepath.Join(dir, s), os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW, 0600)
		}
		f, err := open("pace")
		if err != nil {
			return ctx, nil, err
		}
		m := &repositoryMeter{state: f, limits: l}
		meters = append(meters, m)
		for m.slot == nil {
			if err = ctx.Err(); err != nil {
				return ctx, nil, err
			}
			for i := 0; i < l.Jobs; i++ {
				slot, err := open(fmt.Sprintf("slot-%d", i))
				if err != nil {
					return ctx, nil, err
				}
				if err = unix.Flock(int(slot.Fd()), unix.LOCK_EX|unix.LOCK_NB); err == nil {
					m.slot = slot
					break
				}
				slot.Close()
				if !errors.Is(err, unix.EWOULDBLOCK) {
					return ctx, nil, err
				}
			}
			if m.slot == nil {
				if err = limitWait(ctx, 100*time.Millisecond); err != nil {
					return ctx, nil, err
				}
			}
		}
	}
	ok = true
	if len(meters) > 0 {
		ctx = context.WithValue(ctx, limitKey{}, meters)
	}
	return ctx, release, nil
}

func limitWait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func paceTransfer(ctx context.Context, n int) error {
	meters, _ := ctx.Value(limitKey{}).([]*repositoryMeter)
	for _, m := range meters {
		if err := m.pace(ctx, n); err != nil {
			return err
		}
	}
	return ctx.Err()
}
func (m *repositoryMeter) pace(ctx context.Context, n int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	interval := func(bytes, ops uint64) int64 {
		div := func(a, b uint64) uint64 { return (a-1)/b + 1 }
		return int64(max(div(uint64(n)*1e9, bytes), div(1e9, ops)))
	}
	if n <= 0 {
		return ctx.Err()
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		wait, err := m.reserve(interval(m.limits.Bytes, m.limits.Ops), interval(m.limits.JobBytes, m.limits.JobOps))
		if err != nil || wait <= 0 {
			return err
		}
		if err = limitWait(ctx, wait); err != nil {
			return err
		}
	}
}
func (m *repositoryMeter) reserve(shared, local int64) (time.Duration, error) {
	fd := int(m.state.Fd())
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return time.Millisecond, nil
		}
		return 0, err
	}
	defer unix.Flock(fd, unix.LOCK_UN)
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts); err != nil {
		return 0, err
	}
	now := ts.Nano()
	var buf [8]byte
	count, err := m.state.ReadAt(buf[:], 0)
	if err != nil && !(count == 0 && errors.Is(err, io.EOF)) {
		return 0, err
	}
	if next := max(m.local, int64(binary.BigEndian.Uint64(buf[:]))); next > now {
		return time.Duration(next - now), nil
	}
	binary.BigEndian.PutUint64(buf[:], uint64(now+shared))
	if _, err = m.state.WriteAt(buf[:], 0); err != nil {
		return 0, err
	}
	m.local = now + local
	return 0, nil
}

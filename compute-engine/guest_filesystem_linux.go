//go:build linux

package compute

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const guestFilesystemRecord = "guest-filesystem.json"

var (
	errGuestFilesystemInUse = errors.New("another operation owns guest filesystem recovery")
	errGuestFilesystemStale = errors.New("the original guest agent socket was replaced")
)

type guestFilesystemSocket struct {
	Device uint64 `json:"device"`
	Inode  uint64 `json:"inode"`
	Sec    int64  `json:"changedAtSec"`
	Nsec   int64  `json:"changedAtNsec"`
}

type guestFilesystemIntent struct {
	Operation  string                `json:"operation"`
	Invocation string                `json:"invocation,omitempty"`
	Socket     guestFilesystemSocket `json:"socket"`
}

func guestFilesystemSocketIdentity(socket string) (guestFilesystemSocket, error) {
	var info unix.Stat_t
	if err := unix.Lstat(socket, &info); err != nil {
		return guestFilesystemSocket{}, err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return guestFilesystemSocket{}, errGuestFilesystemStale
	}
	return guestFilesystemSocket{info.Dev, info.Ino, info.Ctim.Sec, info.Ctim.Nsec}, nil
}

// withFrozenGuestFilesystems records ownership before issuing freeze. The
// independent recovery caller can finish thaw after the worker process exits.
func withFrozenGuestFilesystems(ctx context.Context, dir, monitor, operation, invocation string, capture func(context.Context) error) error {
	if !ValidID(operation) || !trustedImportDir(dir) {
		return errGuestFilesystemInUse
	}
	work, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	return WithDefinitionLock(work, dir, true, func() error {
		if _, err := os.Lstat(filepath.Join(dir, guestFilesystemRecord)); err == nil {
			return errGuestFilesystemInUse
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		socket := guestAgentSocket(monitor)
		identity, err := guestFilesystemSocketIdentity(socket)
		if err != nil {
			return err
		}
		var armed bool
		err = withManagedGuestAgent(work, socket, func(agent *guestAgent) error {
			if err := requireGuestFilesystemSocket(socket, identity); err != nil {
				return err
			}
			var state string
			if err := agent.call("guest-fsfreeze-status", nil, &state); err != nil {
				return err
			}
			if state != "thawed" {
				return errGuestFilesystemInUse
			}
			armed = true
			intent := guestFilesystemIntent{Operation: operation, Invocation: invocation, Socket: identity}
			if err := writePrivateJobRecord(dir, guestFilesystemRecord, intent); err != nil {
				return err
			}
			if err := work.Err(); err != nil {
				return err
			}
			var frozen int
			if err := agent.call("guest-fsfreeze-freeze", nil, &frozen); err != nil {
				return err
			}
			if frozen < 1 {
				return errors.New("guest agent froze no local filesystems")
			}
			if err := capture(work); err != nil {
				return err
			}
			if err := work.Err(); err != nil {
				return err
			}
			if err := agent.call("guest-fsfreeze-status", nil, &state); err != nil {
				return err
			}
			if state != "frozen" {
				return errors.New("the guest filesystem thawed before the capture could be confirmed")
			}
			return nil
		})
		if !armed {
			return err
		}
		cleanup, finish := context.WithTimeout(context.WithoutCancel(ctx), 7*time.Second)
		defer finish()
		return errors.Join(err, thawGuestFilesystemsLocked(cleanup, dir, socket, operation))
	})
}

// A confirmed new systemd invocation cannot have inherited a freeze from the
// previous QEMU process. While the invocation is unchanged, always ask QGA.
func reconcileGuestFilesystemIntent(ctx context.Context, dir, monitor, invocation string) error {
	if !trustedImportDir(dir) || !systemdInvocationID.MatchString(invocation) {
		return errGuestFilesystemInUse
	}
	return WithDefinitionLock(ctx, dir, true, func() error {
		var intent guestFilesystemIntent
		if err := readPrivateJobRecord(dir, guestFilesystemRecord, &intent); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		if !ValidID(intent.Operation) {
			return errGuestFilesystemInUse
		}
		if systemdInvocationID.MatchString(intent.Invocation) && intent.Invocation != invocation {
			return clearGuestFilesystemIntent(dir)
		}
		return thawGuestFilesystemsLocked(ctx, dir, guestAgentSocket(monitor), intent.Operation)
	})
}

func recoverGuestFilesystems(ctx context.Context, dir, monitor, operation string) error {
	if !ValidID(operation) || !trustedImportDir(dir) {
		return errGuestFilesystemInUse
	}
	return WithDefinitionLock(ctx, dir, true, func() error {
		return thawGuestFilesystemsLocked(ctx, dir, guestAgentSocket(monitor), operation)
	})
}

func thawGuestFilesystemsLocked(ctx context.Context, dir, socket, operation string) error {
	var intent guestFilesystemIntent
	if err := readPrivateJobRecord(dir, guestFilesystemRecord, &intent); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if intent.Operation != operation {
		return errGuestFilesystemInUse
	}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := requireGuestFilesystemSocket(socket, intent.Socket); err != nil {
			return err
		}
		err := withManagedGuestAgent(ctx, socket, func(agent *guestAgent) error {
			if err := requireGuestFilesystemSocket(socket, intent.Socket); err != nil {
				return err
			}
			var state string
			if err := agent.call("guest-fsfreeze-status", nil, &state); err != nil {
				return err
			}
			if state == "frozen" {
				var thawed int
				if err := agent.call("guest-fsfreeze-thaw", nil, &thawed); err != nil {
					return err
				}
				if err := agent.call("guest-fsfreeze-status", nil, &state); err != nil {
					return err
				}
			}
			if state != "thawed" {
				return errors.New("the guest agent has not confirmed thaw")
			}
			return nil
		})
		if err == nil {
			return clearGuestFilesystemIntent(dir)
		}
		if errors.Is(err, errGuestFilesystemStale) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), err)
		case <-ticker.C:
		}
	}
}

func clearGuestFilesystemIntent(dir string) error {
	if err := os.Remove(filepath.Join(dir, guestFilesystemRecord)); err != nil {
		return err
	}
	return SyncDefinitions(dir)
}

func requireGuestFilesystemSocket(socket string, expected guestFilesystemSocket) error {
	actual, err := guestFilesystemSocketIdentity(socket)
	if err != nil {
		return err
	}
	if actual != expected {
		return errGuestFilesystemStale
	}
	return nil
}

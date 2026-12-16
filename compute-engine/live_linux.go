package compute

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

// Hand QEMU a connected, private descriptor. It never listens on a TCP
// migration port. The other end belongs to the authenticated agent stream.
func migrationChannel(ctx context.Context, socket string, incoming bool) (*os.File, error) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	peer := os.NewFile(uintptr(pair[0]), "migration-peer")
	local := os.NewFile(uintptr(pair[1]), "migration-local")
	defer peer.Close()
	err = withMonitor(ctx, socket, func(m *qmp) error {
		var status Status
		if err := m.call("query-status", &status); err != nil {
			return err
		}
		if incoming && status.State != "inmigrate" || !incoming && status.State != "running" {
			return ErrPowerState
		}
		conn, ok := m.conn.(*net.UnixConn)
		if !ok {
			return ErrPowerState
		}
		const name = "bbhyper-rollout"
		body, err := json.Marshal(m.nextRequest("getfd", map[string]string{"fdname": name}))
		if err != nil {
			return err
		}
		body = append(body, '\n')
		rights := unix.UnixRights(int(peer.Fd()))
		n, oob, err := conn.WriteMsgUnix(body, rights, nil)
		runtime.KeepAlive(peer)
		if err != nil {
			return err
		}
		if n != len(body) || oob != len(rights) {
			return io.ErrShortWrite
		}
		if err = m.awaitResult("getfd", nil); err != nil {
			return err
		}
		command := "migrate"
		if incoming {
			command = "migrate-incoming"
		}
		if err = m.callWith(command, map[string]string{"uri": "fd:" + name}, nil); err != nil {
			_ = m.callWith("closefd", map[string]string{"fdname": name}, nil)
			return err
		}
		return nil
	})
	if err != nil {
		local.Close()
		return nil, err
	}
	return local, nil
}

func migrationFinished(ctx context.Context, socket string, incoming bool) error {
	for {
		var status Status
		var transfer struct{ Status string }
		err := withMonitor(ctx, socket, func(m *qmp) error {
			if err := m.call("query-migrate", &transfer); err != nil {
				return err
			}
			return m.call("query-status", &status)
		})
		if err != nil {
			return err
		}
		if transfer.Status == "completed" {
			if incoming && status.State == "paused" || !incoming && status.State == "postmigrate" {
				return nil
			}
			if status.Running {
				return ErrPowerState
			}
		}
		if transfer.Status == "failed" || transfer.Status == "cancelled" {
			return errors.New("QEMU migration did not complete")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func copyMigration(ctx context.Context, socket string, input io.Reader, output io.Writer) error {
	incoming := input != nil
	channel, err := migrationChannel(ctx, socket, incoming)
	if err != nil {
		return err
	}
	defer channel.Close()
	stop := context.AfterFunc(ctx, func() { _ = unix.Shutdown(int(channel.Fd()), unix.SHUT_RDWR) })
	defer stop()
	if incoming {
		_, err = io.Copy(channel, input)
		if err == nil {
			_ = unix.Shutdown(int(channel.Fd()), unix.SHUT_WR)
		}
	} else {
		_, err = io.Copy(output, channel)
	}
	if err != nil {
		return err
	}
	return migrationFinished(ctx, socket, incoming)
}

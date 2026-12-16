package compute

import (
	"context"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Keep the reservation in the VM supervisor. QMP monitor connections can
// disappear at any point and must never own a guest's lifetime lock.
func serveRolloutWriter(socket, path, vm string, incoming bool, controller uint32) (func(), error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	disk := os.NewFile(uintptr(fd), "writer")
	if !incoming {
		if err = lockRolloutWriter(disk, true); err != nil {
			disk.Close()
			return nil, err
		}
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket + ".writer", Net: "unix"})
	if err != nil {
		disk.Close()
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer disk.Close()
		for {
			conn, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
				raw, err := conn.SyscallConn()
				if err != nil {
					return
				}
				var cred *unix.Ucred
				if err = raw.Control(func(fd uintptr) { cred, _ = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil || cred == nil || cred.Uid != controller {
					return
				}
				requested := make([]byte, len(vm))
				if _, err = io.ReadFull(conn, requested); err != nil || string(requested) != vm {
					return
				}
				if err = lockRolloutWriter(disk, true); err != nil {
					return
				}
				_, _ = conn.Write([]byte{1})
			}()
		}
	}()
	return sync.OnceFunc(func() { _ = listener.Close(); <-done }), nil
}

func claimLiveWriter(ctx context.Context, socket, path, vm string) error {
	probe, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	conn, err := (&net.Dialer{}).DialContext(probe, "unix", socket+".writer")
	if err != nil {
		return err
	}
	defer conn.Close()
	until, _ := probe.Deadline()
	_ = conn.SetDeadline(until)
	if _, err = io.WriteString(conn, vm); err != nil {
		return err
	}
	var ack [1]byte
	if _, err = io.ReadFull(conn, ack[:]); err != nil || ack[0] != 1 {
		return ErrFailoverStorage
	}
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	l := unix.Flock_t{Type: unix.F_WRLCK, Start: 1 << 62, Len: 1}
	if err = unix.FcntlFlock(uintptr(fd), unix.F_OFD_GETLK, &l); err != nil || l.Type != unix.F_WRLCK || l.Pid != -1 {
		return ErrFailoverStorage
	}
	return nil
}

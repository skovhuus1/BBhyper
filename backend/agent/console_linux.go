package agent

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
	"virtualization-platform/compute-engine"
)

func (Linux) OpenConsole(ctx context.Context, id string, kind ConsoleKind) (net.Conn, error) {
	if _, err := compute.Load(compute.DefinitionsDir, id); err != nil {
		return nil, err
	}
	var socket string
	switch kind {
	case SerialConsole:
		socket = compute.SerialSocketPath(id)
	case GraphicalConsole:
		socket = compute.GraphicalSocketPath(id)
	default:
		return nil, errors.New("invalid VM console kind")
	}
	directory, err := os.Lstat(filepath.Dir(socket))
	if err != nil {
		return nil, err
	}
	owner, ok := directory.Sys().(*syscall.Stat_t)
	if !directory.IsDir() || !ok || owner.Uid == 0 || directory.Mode().Perm() != 0700 {
		return nil, errors.New("invalid VM runtime directory")
	}
	link, err := os.Lstat(socket)
	if err != nil {
		return nil, err
	}
	if link.Mode()&os.ModeSocket == 0 {
		return nil, errors.New("invalid VM console socket")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	if err := verifyConsolePeer(conn.(*net.UnixConn), owner.Uid); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func verifyConsolePeer(conn *net.UnixConn, uid uint32) error {
	fd, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var peer *unix.Ucred
	var peerErr error
	if err := fd.Control(func(raw uintptr) {
		peer, peerErr = unix.GetsockoptUcred(int(raw), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return err
	}
	if peerErr != nil {
		return peerErr
	}
	if peer.Uid != uid {
		return errors.New("VM console peer has unexpected ownership")
	}
	return nil
}

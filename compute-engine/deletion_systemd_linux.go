package compute

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

func cleanSystemdVMState(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var dialer net.Dialer
	socket, err := dialer.DialContext(ctx, "unix", "/run/systemd/private")
	if err != nil {
		return fmt.Errorf("connect to systemd: %w", err)
	}
	defer socket.Close()
	raw, err := socket.(*net.UnixConn).SyscallConn()
	if err != nil {
		return err
	}
	var peer *unix.Ucred
	var peerErr error
	if err := raw.Control(func(fd uintptr) {
		peer, peerErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return err
	}
	if peerErr != nil {
		return peerErr
	}
	if peer.Uid != 0 {
		return errors.New("systemd socket peer is not root")
	}
	conn, err := dbus.NewConn(socket, dbus.WithContext(ctx))
	if err != nil {
		return err
	}
	defer conn.Close()
	// This is systemd's peer connection. It uses EXTERNAL authentication without a bus daemon Hello.
	if err := conn.Auth([]dbus.Auth{dbus.AuthExternal(strconv.Itoa(os.Geteuid()))}); err != nil {
		return fmt.Errorf("authenticate to systemd: %w", err)
	}
	manager := conn.Object("org.freedesktop.systemd1", "/org/freedesktop/systemd1")
	unit := "bbhyper-vm@" + id + ".service"
	if err := manager.CallWithContext(ctx, "org.freedesktop.systemd1.Manager.CleanUnit", 0, unit, []string{"state"}).Err; err != nil {
		return fmt.Errorf("clean VM state with systemd: %w", err)
	}

	// CleanUnit acknowledges the request before systemd has removed the directory.
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		state, err := InspectVMState("/var/lib", id)
		if err != nil || !state.Directory {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for systemd to remove VM state: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

package main

import (
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

type systemdNotifier struct {
	socket   *net.UnixConn
	interval time.Duration
}

func openSystemdNotifier() (systemdNotifier, error) {
	delay, err := watchdogInterval(os.Getenv("WATCHDOG_USEC"), os.Getenv("WATCHDOG_PID"), os.Getpid())
	if err != nil {
		return systemdNotifier{}, err
	}
	path := os.Getenv("NOTIFY_SOCKET")
	if path == "" {
		if delay > 0 {
			return systemdNotifier{}, errors.New("watchdog requires a systemd notification socket")
		}
		return systemdNotifier{}, nil
	}
	if !strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "@") {
		return systemdNotifier{}, errors.New("invalid systemd notification socket")
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return systemdNotifier{}, fmt.Errorf("open systemd notification socket: %w", err)
	}
	return systemdNotifier{socket: conn, interval: delay}, nil
}

func watchdogInterval(usec, pid string, process int) (time.Duration, error) {
	if usec == "" {
		return 0, nil
	}
	if pid != "" {
		target, err := strconv.Atoi(pid)
		if err != nil || target <= 0 {
			return 0, errors.New("invalid systemd watchdog PID")
		}
		if target != process {
			return 0, nil
		}
	}
	value, err := strconv.ParseUint(usec, 10, 64)
	if err != nil || value == 0 || value > uint64(math.MaxInt64/int64(time.Microsecond)) {
		return 0, errors.New("invalid systemd watchdog interval")
	}
	return time.Duration(value) * time.Microsecond, nil
}

func (n systemdNotifier) send(message string) error {
	if n.socket == nil {
		return nil
	}
	if err := n.socket.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	if _, err := n.socket.Write([]byte(message)); err != nil {
		return fmt.Errorf("notify systemd: %w", err)
	}
	return nil
}

func (n systemdNotifier) close() {
	if n.socket != nil {
		_ = n.socket.Close()
	}
}

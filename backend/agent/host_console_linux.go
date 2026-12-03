package agent

import (
	"bytes"
	"context"
	"embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const hostConsoleSocket = "/run/bbhyper-host-console/terminal.sock"
const hostConsoleUnit = "bbhyper-host-console.socket"

//go:embed units/bbhyper-host-console.socket units/bbhyper-host-console@.service
var hostConsoleUnits embed.FS

func NewHostConsole(ctx context.Context) (HostConsoleDial, error) {
	if os.Geteuid() != 0 {
		return nil, nil
	}
	for _, path := range []string{
		"/etc/bbhyper/version", "/run/systemd/system", "/usr/lib/bbhyper/bbhyper-agent", "/bin/bash", "/dev/ptmx",
	} {
		if _, err := os.Stat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			return nil, err
		}
	}
	if !trustedHostConsoleSocket() {
		setup, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_, reason, err := runSystemBootService(setup, defaultNodeUpdateTransactions, nil,
			"/usr/lib/bbhyper/bbhyper-agent", "--prepare-host-console")
		if err != nil {
			return nil, fmt.Errorf("prepare host console: %w: %s", err, reason)
		}
	}
	if !trustedHostConsoleSocket() {
		return nil, errors.New("the private host console socket is unavailable")
	}
	return func(ctx context.Context) (net.Conn, error) {
		if !trustedHostConsoleSocket() {
			return nil, errors.New("the private host console socket is unavailable")
		}
		var dial net.Dialer
		return dial.DialContext(ctx, "unix", hostConsoleSocket)
	}, nil
}

func trustedHostConsoleSocket() bool {
	var folder, socket unix.Stat_t
	return unix.Lstat(filepath.Dir(hostConsoleSocket), &folder) == nil &&
		folder.Uid == 0 && folder.Mode&(unix.S_IFMT|0077) == unix.S_IFDIR &&
		unix.Lstat(hostConsoleSocket, &socket) == nil &&
		socket.Uid == 0 && socket.Mode&(unix.S_IFMT|0077) == unix.S_IFSOCK
}

func PrepareHostConsole(ctx context.Context) error {
	if os.Geteuid() != 0 {
		return errors.New("host console preparation requires root")
	}
	for _, unit := range []string{hostConsoleUnit, "bbhyper-host-console@.service"} {
		if err := installHostConsoleUnit(unit); err != nil {
			return err
		}
	}
	for _, args := range [][]string{{"daemon-reload"}, {"start", hostConsoleUnit}} {
		command := exec.CommandContext(ctx, "/usr/bin/systemctl", args...)
		if output, err := command.CombinedOutput(); err != nil {
			return fmt.Errorf("load host console service: %w: %s", err, output)
		}
	}
	if !trustedHostConsoleSocket() {
		return errors.New("the host console socket must be private and root-owned")
	}
	return nil
}

func installHostConsoleUnit(name string) error {
	data, err := hostConsoleUnits.ReadFile("units/" + name)
	if err != nil {
		return err
	}
	const directory = "/etc/systemd/system"
	path := filepath.Join(directory, name)
	var existing unix.Stat_t
	if err := unix.Lstat(path, &existing); err == nil {
		if existing.Uid != 0 || existing.Mode&(unix.S_IFMT|0022) != unix.S_IFREG {
			return fmt.Errorf("invalid host console unit %s", name)
		}
		current, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Equal(current, data) {
			return nil
		}
		if !bytes.HasPrefix(current, []byte("# Managed by BBHyper.\n")) {
			return fmt.Errorf("host console unit conflicts with %s", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.CreateTemp(directory, ".bbhyper-host-console-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := file.Chmod(0644); err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func ServeHostConsole() error {
	if os.Geteuid() != 0 {
		return errors.New("a host console requires root")
	}
	for _, file := range []*os.File{os.Stdin, os.Stdout} {
		if kind, err := unix.GetsockoptInt(int(file.Fd()), unix.SOL_SOCKET, unix.SO_TYPE); err != nil || kind != unix.SOCK_STREAM {
			return errors.New("a host console requires its local systemd socket")
		}
	}
	return serveHostTerminal(os.Stdin, os.Stdout)
}

func serveHostTerminal(input io.Reader, output io.Writer) error {
	master, slave, err := openHostTerminal()
	if err != nil {
		return err
	}
	defer master.Close()
	defer slave.Close()

	command := exec.Command("/bin/bash", "-l", "-i")
	command.Dir = "/root"
	command.Env = []string{
		"HOME=/root", "USER=root", "LOGNAME=root", "SHELL=/bin/bash", "TERM=xterm-256color",
		"LANG=C.UTF-8", "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}
	command.Stdin, command.Stdout, command.Stderr = slave, slave, slave
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := command.Start(); err != nil {
		return err
	}
	_ = slave.Close()
	defer func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	}()
	if _, err := output.Write([]byte{hostConsoleReady}); err != nil {
		return err
	}

	finished := make(chan error, 2)
	go func() { finished <- readHostTerminalInput(input, master) }()
	go func() {
		_, err := io.Copy(output, master)
		if errors.Is(err, unix.EIO) {
			err = nil // Linux PTYs return EIO once the last slave descriptor closes.
		}
		finished <- err
	}()
	err = <-finished
	if errors.Is(err, io.EOF) || errors.Is(err, unix.EPIPE) || errors.Is(err, unix.ECONNRESET) {
		return nil
	}
	return err
}

func openHostTerminal() (*os.File, *os.File, error) {
	const noControl = os.O_RDWR | unix.O_NOCTTY
	master, err := os.OpenFile("/dev/ptmx", noControl|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	fd := int(master.Fd())
	fail := func(err error) (*os.File, *os.File, error) {
		master.Close()
		return nil, nil, err
	}
	id, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		return fail(err)
	}
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		return fail(err)
	}
	if err := unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
		return fail(err)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", id), noControl, 0)
	if err != nil {
		return fail(err)
	}
	return master, slave, nil
}

func readHostTerminalInput(reader io.Reader, master *os.File) error {
	var length [2]byte
	var buffer [hostConsoleMaxInput + 1]byte
	for {
		if _, err := io.ReadFull(reader, length[:]); err != nil {
			return err
		}
		n := binary.BigEndian.Uint16(length[:])
		if n < 2 || int(n) > len(buffer) {
			return ErrProtocol
		}
		frame := buffer[:n]
		if _, err := io.ReadFull(reader, frame); err != nil {
			return err
		}
		if !validHostConsoleFrame(frame) {
			return ErrProtocol
		}
		if frame[0] == hostConsoleInput {
			if _, err := master.Write(frame[1:]); err != nil {
				return err
			}
		} else {
			size := unix.Winsize{Col: binary.BigEndian.Uint16(frame[1:3]), Row: binary.BigEndian.Uint16(frame[3:5])}
			if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &size); err != nil {
				return err
			}
		}
	}
}

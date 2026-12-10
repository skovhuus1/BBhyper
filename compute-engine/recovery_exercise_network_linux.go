package compute

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const exerciseSocketName = "link.sock"

// Each segment has only an AF_UNIX listener. No host IP endpoint, TAP, bridge,
// NAT, or forwarding route is installed. Frames use QEMU's stream framing.
type recoveryExerciseSegment struct {
	listener *net.UnixListener
	mu       sync.Mutex
	ports    map[*recoveryExercisePort]bool
	workers  sync.WaitGroup
	closed   bool
	limit    int
}

type recoveryExercisePort struct {
	conn   net.Conn
	queue  chan []byte
	closed chan struct{}
}

func newRecoveryExerciseSegment(directory string, limit int) (*recoveryExerciseSegment, error) {
	if err := os.Mkdir(directory, 0700); err != nil {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(directory, exerciseSocketName), Net: "unix"})
	if err != nil {
		return nil, err
	}
	segment := &recoveryExerciseSegment{listener: listener, ports: make(map[*recoveryExercisePort]bool), limit: limit}
	segment.workers.Go(segment.accept)
	return segment, nil
}

func (segment *recoveryExerciseSegment) accept() {
	for {
		conn, err := segment.listener.AcceptUnix()
		if err != nil {
			return
		}
		if !segment.attach(conn) {
			conn.Close()
		}
	}
}

func (segment *recoveryExerciseSegment) attach(conn net.Conn) bool {
	segment.mu.Lock()
	defer segment.mu.Unlock()
	if segment.closed || len(segment.ports) >= segment.limit {
		return false
	}
	port := &recoveryExercisePort{conn: conn, queue: make(chan []byte, 64), closed: make(chan struct{})}
	segment.ports[port] = true
	segment.workers.Go(func() { segment.forward(port) })
	segment.workers.Go(port.write)
	return true
}

func (segment *recoveryExerciseSegment) forward(port *recoveryExercisePort) {
	defer func() {
		port.conn.Close()
		segment.mu.Lock()
		delete(segment.ports, port)
		close(port.closed)
		segment.mu.Unlock()
	}()
	var header [4]byte
	for {
		if _, err := io.ReadFull(port.conn, header[:]); err != nil {
			return
		}
		frame, err := readRecoveryExerciseEthernet(port.conn, header[:])
		if err != nil {
			return
		}
		segment.mu.Lock()
		for destination := range segment.ports {
			if destination == port {
				continue
			}
			select {
			case destination.queue <- frame:
			default: // A full receiver queue cannot stall the other ports.
			}
		}
		segment.mu.Unlock()
	}
}

func readRecoveryExerciseEthernet(source io.Reader, header []byte) ([]byte, error) {
	size := binary.BigEndian.Uint32(header)
	if size < 14 || size > 65536 {
		return nil, errors.New("invalid exercise Ethernet frame length")
	}
	frame := make([]byte, len(header)+int(size))
	copy(frame, header)
	if _, err := io.ReadFull(source, frame[len(header):]); err != nil {
		return nil, err
	}
	return frame, nil
}

func writeRecoveryExerciseEthernet(destination io.Writer, frame []byte) error {
	data := make([]byte, 4+len(frame))
	binary.BigEndian.PutUint32(data[:4], uint32(len(frame)))
	copy(data[4:], frame)
	n, err := destination.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func (port *recoveryExercisePort) write() {
	defer port.conn.Close()
	for {
		select {
		case <-port.closed:
			return
		case frame := <-port.queue:
			if err := port.conn.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
				return
			}
			if _, err := port.conn.Write(frame); err != nil {
				return
			}
		}
	}
}

func (segment *recoveryExerciseSegment) Close() {
	segment.mu.Lock()
	segment.closed = true
	segment.listener.Close()
	for port := range segment.ports {
		port.conn.Close()
	}
	segment.mu.Unlock()
	segment.workers.Wait()
}

type restoredExerciseNetwork struct {
	directory string
	mac       string
	address   netip.Prefix
	configure bool
}

var errExerciseGuestAddress = errors.New("exercise guest did not confirm the requested IPv4 address")

func (mapping restoredExerciseNetwork) waitForAddress(ctx context.Context, socket string) error {
	delay := time.NewTicker(400 * time.Millisecond)
	defer delay.Stop()
	configured := !mapping.configure
	for {
		err := withGuestAgent(ctx, socket, func(client *guestAgent) error {
			var interfaces []guestAgentInterface
			if err := client.call("guest-network-get-interfaces", nil, &interfaces); err != nil {
				return err
			}
			for _, device := range interfaces {
				mac, err := net.ParseMAC(device.HardwareAddress)
				if err != nil || mac.String() != mapping.mac {
					continue
				}
				if !configured {
					if err := configureLinuxExerciseIPv4(ctx, client, device.Name, mapping.address); err != nil {
						return err
					}
					configured = true
					return errExerciseGuestAddress // Read the interface again after configuration.
				}
				for _, item := range device.Addresses {
					if item.IP == mapping.address.Addr().String() && item.Prefix == mapping.address.Bits() {
						return nil
					}
				}
			}
			return errExerciseGuestAddress
		})
		if err == nil {
			return nil
		}
		if errors.Is(err, errExerciseIPv4Configuration) {
			return errExerciseGuestAddress
		}
		select {
		case <-ctx.Done():
			return errors.Join(errExerciseGuestAddress, ctx.Err())
		case <-delay.C:
		}
	}
}

var errExerciseIPv4Configuration = errors.New("the guest could not apply the isolated IPv4 configuration")

func configureLinuxExerciseIPv4(ctx context.Context, client *guestAgent, name string, address netip.Prefix) error {
	if name == "" || len(name) > 15 || name[0] == '-' {
		return errExerciseIPv4Configuration
	}
	for _, path := range []string{"/usr/sbin/ip", "/sbin/ip", "/bin/ip", "/bin/busybox"} {
		var prefix []string
		if path == "/bin/busybox" {
			prefix = []string{"ip"}
		}
		if verifyRestoreApplication(ctx, client, path, append(prefix, "link", "set", "dev", name, "up")) != nil {
			continue
		}
		if verifyRestoreApplication(ctx, client, path, append(prefix, "-4", "addr", "flush", "dev", name)) == nil &&
			verifyRestoreApplication(ctx, client, path, append(prefix, "-4", "addr", "add", address.String(), "dev", name)) == nil {
			return nil
		}
	}
	return errExerciseIPv4Configuration
}

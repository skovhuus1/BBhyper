//go:build linux

package compute

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/storage-engine"
)

const (
	zfsDiskSocket     = "bbh-zfs-system-disk"
	zfsDiskListener   = "bbh-zfs-disk-listener"
	zfsDiskSocketDir  = "/run/bbhyper-vm-disks/"
	zfsDiskTimeout    = 16 * time.Second
	zfsDiskDescriptor = byte('D')
)

func ZFSSystemDiskReady() bool {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return false
	}
	const services = "/etc/systemd/system/"
	for _, name := range []string{"bbhyper-vm-disk@.socket", "bbhyper-vm-disk@.service", "bbhyper-vm@.service"} {
		if runtimeFile(services+name) != nil {
			return false
		}
	}
	data, err := os.ReadFile(services + "bbhyper-vm@.service")
	return err == nil && strings.Contains(string(data), "\nOpenFile="+zfsDiskSocketDir+"%i.sock:"+zfsDiskSocket+":graceful\n")
}

func systemdDiskFD(name string) (*os.File, error) {
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) || os.Getenv("LISTEN_FDS") != "1" ||
		os.Getenv("LISTEN_FDNAMES") != name {
		return nil, errors.New("systemd did not supply the VM disk socket")
	}
	unix.CloseOnExec(3)
	return os.NewFile(3, name), nil
}

func zfsDiskRequest(d Definition) [sha256.Size]byte {
	return sha256.Sum256([]byte(d.ID + "/" + d.ZFSVolume.PoolGUID + "/" + d.ZFSVolume.VolumeGUID +
		"/" + strconv.FormatUint(d.SystemDiskBytes(), 10)))
}

// ServeZFSSystemDisk receives a socket from PID 1 and hands out one verified
// volume. The VM service has a closed device policy and never opens a zvol path.
func ServeZFSSystemDisk(ctx context.Context, id string) error {
	if !ValidID(id) || os.Geteuid() != 0 {
		return errors.New("the VM disk listener requires a valid VM and root")
	}
	descriptor, err := systemdDiskFD(zfsDiskListener)
	if err != nil {
		return err
	}
	listener, err := net.FileListener(descriptor)
	descriptor.Close()
	if err != nil {
		return err
	}
	defer listener.Close()
	socket, ok := listener.(*net.UnixListener)
	if !ok || socket.Addr().String() != zfsDiskSocketDir+id+".sock" {
		return errors.New("the VM disk listener does not match the definition")
	}
	ctx, cancel := context.WithTimeout(ctx, zfsDiskTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := socket.SetDeadline(deadline); err != nil {
		return err
	}
	conn, err := socket.AcceptUnix()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	if err := ensureRootDiskPeer(conn); err != nil {
		return err
	}
	var request [sha256.Size]byte
	if _, err := io.ReadFull(conn, request[:]); err != nil {
		if errors.Is(err, io.EOF) {
			// A QCOW2 guest closes the unused connection during launcher startup.
			return nil
		}
		return err
	}
	return WithDefinitionLock(ctx, DefinitionsDir, false, func() error {
		retired, err := DefinitionRetired(DefinitionsDir, id)
		if err != nil {
			return err
		}
		if retired {
			return ErrVMRetired
		}
		d, err := Load(DefinitionsDir, id)
		if err != nil {
			return err
		}
		if !d.ZFSVolume.Valid() || request != zfsDiskRequest(d) {
			return errors.New("the requested system disk does not match the VM definition")
		}
		device, err := storage.OpenVMVolumeDevice(ctx, d.ID, d.ZFSVolume, d.SystemDiskBytes())
		if err != nil {
			return err
		}
		defer device.Close()
		if err := lockZFSSystemDisk(ctx, device); err != nil {
			return err
		}
		return sendZFSSystemDisk(conn, device)
	})
}

// udev may briefly take a shared lock while processing a newly created zvol.
// The exclusive lock stays with the open file description sent to QEMU.
func lockZFSSystemDisk(ctx context.Context, device *os.File) error {
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		err := unix.Flock(int(device.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			return err
		}
		select {
		case <-probe.Done():
			return probe.Err()
		case <-ticker.C:
		}
	}
}

func growStoppedZFSSystemDisk(ctx context.Context, d Definition, target uint64) error {
	current := d.SystemDiskBytes()
	volume, err := storage.ReadVMVolume(ctx, d.ID, d.ZFSVolume)
	if err != nil {
		return err
	}
	if volume.SizeBytes != current && volume.SizeBytes != target {
		return ErrDiskResizeSize
	}
	file, err := storage.OpenVMVolumeForRead(ctx, d.ID, d.ZFSVolume, volume.SizeBytes)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := lockZFSSystemDisk(ctx, file); err != nil {
		return err
	}
	if _, err := storage.GrowVMVolume(ctx, d.ID, d.ZFSVolume, current, target); err != nil {
		return err
	}
	return storage.CheckVMVolumeReadHandle(file, target)
}

func ensureRootDiskPeer(conn *net.UnixConn) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var peer *unix.Ucred
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		peer, sockErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return err
	}
	if sockErr != nil || peer == nil || peer.Uid != 0 {
		return errors.New("the VM disk socket peer is not privileged")
	}
	return nil
}

func sendZFSSystemDisk(conn *net.UnixConn, device *os.File) error {
	rights := unix.UnixRights(int(device.Fd()))
	n, oob, err := conn.WriteMsgUnix([]byte{zfsDiskDescriptor}, rights, nil)
	if err != nil {
		return err
	}
	if n != 1 || oob != len(rights) {
		return io.ErrShortWrite
	}
	return nil
}

func receiveZFSSystemDisk(conn *net.UnixConn) (*os.File, error) {
	var marker [1]byte
	oob := make([]byte, unix.CmsgSpace(4))
	n, oobN, flags, _, err := conn.ReadMsgUnix(marker[:], oob)
	if err != nil {
		return nil, err
	}
	messages, err := unix.ParseSocketControlMessage(oob[:oobN])
	if err != nil {
		return nil, err
	}
	var descriptors []int
	for _, message := range messages {
		rights, err := unix.ParseUnixRights(&message)
		if err == nil {
			descriptors = append(descriptors, rights...)
		}
	}
	if n != 1 || marker[0] != zfsDiskDescriptor || flags&unix.MSG_CTRUNC != 0 ||
		len(messages) != 1 || len(descriptors) != 1 {
		for _, fd := range descriptors {
			unix.Close(fd)
		}
		return nil, errors.New("the VM disk listener did not provide one disk descriptor")
	}
	unix.CloseOnExec(descriptors[0])
	return os.NewFile(uintptr(descriptors[0]), zfsDiskSocket), nil
}

func openZFSSystemDisk(ctx context.Context, d Definition) (*os.File, error) {
	socket, err := systemdDiskFD(zfsDiskSocket)
	if !d.ZFSVolume.Valid() {
		if socket != nil {
			socket.Close()
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	connection, err := net.FileConn(socket)
	socket.Close()
	if err != nil {
		return nil, err
	}
	defer connection.Close()
	conn, ok := connection.(*net.UnixConn)
	if !ok || conn.RemoteAddr().String() != zfsDiskSocketDir+d.ID+".sock" {
		return nil, errors.New("systemd supplied a different VM disk socket")
	}
	if err := ensureRootDiskPeer(conn); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, zfsDiskTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	request := zfsDiskRequest(d)
	if _, err := conn.Write(request[:]); err != nil {
		return nil, err
	}
	device, err := receiveZFSSystemDisk(conn)
	if err != nil {
		return nil, err
	}
	if err := storage.CheckVMVolumeDevice(device, d.SystemDiskBytes()); err != nil {
		device.Close()
		return nil, err
	}
	return device, nil
}

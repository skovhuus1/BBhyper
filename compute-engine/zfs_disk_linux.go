//go:build linux

package compute

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"os"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/storage-engine"
)

const (
	zfsDiskSocket     = "bbh-zfs-system-disk"
	zfsDiskSocketPath = "/run/bbhyper-vm-disks/broker.sock"
	zfsDiskTimeout    = 16 * time.Second
	zfsDiskDescriptor = byte('D')
)

func ZFSSystemDiskReady() bool {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return false
	}
	const services = "/etc/systemd/system/"
	for _, name := range []string{"bbhyper-vm-disk.socket", "bbhyper-vm-disk@.service", "bbhyper-vm@.service"} {
		if runtimeFile(services+name) != nil {
			return false
		}
	}
	data, err := os.ReadFile(services + "bbhyper-vm@.service")
	return err == nil && strings.Contains(string(data), "\nOpenFile="+zfsDiskSocketPath+":"+zfsDiskSocket+":graceful\n")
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
	request := d.ID + "/" + d.ZFSVolume.PoolGUID + "/" + d.ZFSVolume.VolumeGUID + "/" + strconv.FormatUint(d.SystemDiskBytes(), 10)
	if d.Clustered() {
		request += "/" + d.Revision()
	}
	return sha256.Sum256([]byte(request))
}

func vmDiskRequest(d Definition) [sha256.Size]byte {
	if d.DataDisks.bootMountedCount() == 0 && d.SystemDiskStorageID == "" {
		return zfsDiskRequest(d)
	}
	return sha256.Sum256([]byte("bbhyper-vm-disks/v1/" + d.ID + "/" + d.Revision()))
}

// ServeZFSSystemDisk receives a connection from PID 1. Kernel peer credentials
// identify the VM unit before the broker opens any disks from its definition.
func ServeZFSSystemDisk(ctx context.Context) error {
	if os.Geteuid() != 0 {
		return errors.New("the VM disk listener requires root")
	}
	connection, err := net.FileConn(os.Stdin)
	os.Stdin.Close()
	if err != nil {
		return err
	}
	defer connection.Close()
	conn, ok := connection.(*net.UnixConn)
	if !ok || conn.LocalAddr().String() != zfsDiskSocketPath {
		return errors.New("systemd supplied a different VM disk socket")
	}
	ctx, cancel := context.WithTimeout(ctx, zfsDiskTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	id, err := zfsDiskPeerVM(conn)
	if err != nil {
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
		if err := EnsureVMStorageMoveIdle(DefinitionsDir, id); err != nil {
			return err
		}
		d, err := Load(DefinitionsDir, id)
		if err != nil {
			return err
		}
		if request != vmDiskRequest(d) || !d.ZFSVolume.Valid() && d.SystemDiskStorageID == "" && d.DataDisks.bootMountedCount() == 0 {
			return errors.New("the requested disks do not match the VM definition")
		}
		return sendVMDefinitionDisks(ctx, conn, d)
	})
}

func sendVMDefinitionDisks(ctx context.Context, conn *net.UnixConn, d Definition) error {
	var files []*os.File
	defer func() { closeVMDataDiskFiles(files) }()
	if d.ZFSVolume.Valid() {
		device, err := storage.OpenVMVolumeDevice(ctx, d.ID, d.ZFSVolume, d.SystemDiskBytes())
		if err != nil {
			return err
		}
		files = append(files, device)
		if err := lockZFSSystemDisk(ctx, device); err != nil {
			return err
		}
	} else if d.SystemDiskStorageID != "" {
		file, err := openMountedSystemDisk(ctx, d, os.O_RDWR)
		if err != nil {
			return err
		}
		files = append(files, file)
		if err := lockZFSSystemDisk(ctx, file); err != nil {
			return err
		}
	}
	for _, disk := range d.DataDisks {
		if disk.StorageID == "" || disk.Disconnected {
			continue
		}
		file, err := openMountedVMDataDisk(ctx, d.ID, disk, os.O_RDWR)
		if err != nil {
			return err
		}
		files = append(files, file)
	}
	return sendVMDiskDescriptors(conn, files)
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
	if err := growManagedZFSVolume(ctx, d, target); err != nil {
		return err
	}
	return storage.CheckVMVolumeReadHandle(file, target)
}

func rootDiskPeer(conn *net.UnixConn) (*unix.Ucred, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil, err
	}
	var peer *unix.Ucred
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		peer, sockErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return nil, err
	}
	if sockErr != nil || peer == nil || peer.Uid != 0 {
		return nil, errors.New("the VM disk socket peer is not privileged")
	}
	return peer, nil
}

func zfsDiskPeerVM(conn *net.UnixConn) (string, error) {
	peer, err := rootDiskPeer(conn)
	if err != nil {
		return "", err
	}
	if peer.Pid <= 1 {
		return "", errors.New("the VM disk socket has no launcher process")
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(int(peer.Pid)) + "/cgroup")
	if err != nil {
		return "", err
	}
	return zfsDiskVMFromCgroup(string(data))
}

func zfsDiskVMFromCgroup(value string) (string, error) {
	for line := range strings.SplitSeq(value, "\n") {
		group, unified := strings.CutPrefix(line, "0::")
		if !unified {
			continue
		}
		unit, service := strings.CutSuffix(path.Base(group), ".service")
		id, vm := strings.CutPrefix(unit, "bbhyper-vm@")
		if service && vm && ValidID(id) {
			return id, nil
		}
	}
	return "", errors.New("the VM disk socket peer is outside a BBHyper VM unit")
}

func sendVMDiskDescriptors(conn *net.UnixConn, files []*os.File) error {
	if len(files) < 1 || len(files) > MaxVMDataDiskSlots+1 {
		return ErrVMDataDiskConflict
	}
	descriptors := make([]int, len(files))
	for i, file := range files {
		descriptors[i] = int(file.Fd())
	}
	rights := unix.UnixRights(descriptors...)
	n, oob, err := conn.WriteMsgUnix([]byte{zfsDiskDescriptor}, rights, nil)
	if err != nil {
		return err
	}
	if n != 1 || oob != len(rights) {
		return io.ErrShortWrite
	}
	return nil
}

func receiveVMDiskDescriptors(conn *net.UnixConn, count int) ([]*os.File, error) {
	var marker [1]byte
	oob := make([]byte, unix.CmsgSpace(4*(MaxVMDataDiskSlots+1)))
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
		len(messages) != 1 || len(descriptors) != count {
		for _, fd := range descriptors {
			unix.Close(fd)
		}
		return nil, errors.New("the VM disk listener did not provide the requested disk descriptors")
	}
	files := make([]*os.File, len(descriptors))
	for i, fd := range descriptors {
		unix.CloseOnExec(fd)
		files[i] = os.NewFile(uintptr(fd), zfsDiskSocket)
	}
	return files, nil
}

func openSingleSystemDisk(ctx context.Context, d Definition) (*os.File, error) {
	if d.DataDisks.bootMountedCount() != 0 {
		return nil, ErrVMDataDiskUnsupported
	}
	system, _, err := openVMDisks(ctx, d)
	return system, err
}

func openVMDisks(ctx context.Context, d Definition) (*os.File, []*os.File, error) {
	count := d.DataDisks.bootMountedCount()
	if d.ZFSVolume.Valid() || d.SystemDiskStorageID != "" {
		count++
	}
	socket, err := systemdDiskFD(zfsDiskSocket)
	if count == 0 {
		if socket != nil {
			socket.Close()
		}
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	connection, err := net.FileConn(socket)
	socket.Close()
	if err != nil {
		return nil, nil, err
	}
	defer connection.Close()
	conn, ok := connection.(*net.UnixConn)
	if !ok || conn.RemoteAddr().String() != zfsDiskSocketPath {
		return nil, nil, errors.New("systemd supplied a different VM disk socket")
	}
	if _, err := rootDiskPeer(conn); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, zfsDiskTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, nil, err
	}
	request := vmDiskRequest(d)
	if _, err := conn.Write(request[:]); err != nil {
		return nil, nil, err
	}
	files, err := receiveVMDiskDescriptors(conn, count)
	if err != nil {
		return nil, nil, err
	}
	switch {
	case d.ZFSVolume.Valid():
		err = storage.CheckVMVolumeDevice(files[0], d.SystemDiskBytes())
	case d.SystemDiskStorageID != "":
		err = verifyMountedSystemDiskDescriptor(files[0], d)
	default:
		return nil, files, nil
	}
	if err != nil {
		closeVMDataDiskFiles(files)
		return nil, nil, err
	}
	return files[0], files[1:], nil
}

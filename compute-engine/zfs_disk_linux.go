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
	"virtualization-platform/cluster-engine"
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

func zfsDiskRequest(d Definition, incoming *LiveMigrationVMRequest) [sha256.Size]byte {
	request := d.ID + "/" + d.ZFSVolume.PoolGUID + "/" + d.ZFSVolume.VolumeGUID + "/" + strconv.FormatUint(d.SystemDiskBytes(), 10)
	if d.Clustered() {
		request += "/" + d.Revision()
	}
	if incoming != nil && incoming.usesReservedDisk() {
		request += "/incoming/" + incoming.Handoff.ID + "/" + incoming.Invocation + "/" +
			incoming.DestinationDisk.PoolGUID + "/" + incoming.DestinationDisk.VolumeGUID
	}
	return sha256.Sum256([]byte(request))
}

// ServeZFSSystemDisk receives a connection from PID 1. The connecting VM unit
// is derived from kernel peer credentials before its disk can be requested.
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
		device, err := openAuthorizedZFSSystemDisk(ctx, d, request)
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

func openAuthorizedZFSSystemDisk(ctx context.Context, d Definition, request [sha256.Size]byte) (*os.File, error) {
	var preparing liveMigrationPreparationRecord
	err := readPrivateJobRecord(DefinitionsDir, incomingMigrationIntentName(d.ID), &preparing)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if preparing.DestinationDisk == (storage.VMVolumeRef{}) {
		if !d.ZFSVolume.Valid() || request != zfsDiskRequest(d, nil) {
			return nil, errors.New("the requested system disk does not match the VM definition")
		}
		return storage.OpenVMVolumeDevice(ctx, d.ID, d.ZFSVolume, d.SystemDiskBytes())
	}
	if preparing.StopInvocation != "" || preparing.StopGroup != "" {
		return nil, ErrLiveMigrationDiscard
	}
	unitName := "bbhyper-vm@" + d.ID + ".service"
	unit, err := readLiveMigrationUnit(ctx, unitName)
	if err != nil {
		return nil, err
	}
	if (unit.state != "activating" && unit.state != "active") || !validLiveMigrationUnitGroup(unit.group, unitName) {
		return nil, ErrLiveMigrationDestination
	}
	permit, err := readIncomingMigrationPermit(d, path.Dir(SocketPath(d.ID)), unit.invocation)
	if err != nil {
		return nil, err
	}
	input := preparing.LiveMigrationPreparation
	if permit.Handoff != input.Handoff || permit.DefinitionRevision != input.DefinitionRevision ||
		permit.CPU != preparing.CPU || permit.DestinationDisk != preparing.DestinationDisk {
		return nil, ErrLiveMigrationDestination
	}
	node, err := localOwnershipNode()
	if err != nil {
		return nil, err
	}
	if err := cluster.ConfirmHostLiveMigrationPreparation(ctx, ownershipDirectory, node, input.Handoff); err != nil {
		return nil, err
	}
	return openReservedMigrationDiskRequest(ctx, DefinitionsDir, d, permit, request)
}

func openReservedMigrationDiskRequest(ctx context.Context, directory string, d Definition, permit LiveMigrationVMRequest, request [sha256.Size]byte) (*os.File, error) {
	if !permit.Valid() || !permit.usesReservedDisk() || request != zfsDiskRequest(d, &permit) {
		return nil, ErrLiveMigrationDiskReservation
	}
	preparation := LiveMigrationPreparation{Handoff: permit.Handoff, DefinitionRevision: permit.DefinitionRevision}
	plan, err := loadReservedMigrationDisk(directory, d, preparation, permit.DestinationDisk)
	if err != nil {
		return nil, err
	}
	return plan.storage().OpenDevice(ctx, plan.VolumeGUID)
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

func openZFSSystemDisk(ctx context.Context, d Definition, incoming *LiveMigrationVMRequest) (*os.File, error) {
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
	if !ok || conn.RemoteAddr().String() != zfsDiskSocketPath {
		return nil, errors.New("systemd supplied a different VM disk socket")
	}
	if _, err := rootDiskPeer(conn); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, zfsDiskTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	request := zfsDiskRequest(d, incoming)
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

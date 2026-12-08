//go:build linux

package compute

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/storage-engine"
)

func TestZFSSystemDiskAuthenticatesTheVMUnit(t *testing.T) {
	const id = "40f01c7a-14f8-45df-8ee8-365d8dfca102"
	group := "0::/system.slice/system-bbhyper\\x2dvm.slice/bbhyper-vm@" + id + ".service\n"
	if got, err := zfsDiskVMFromCgroup(group); err != nil || got != id {
		t.Fatalf("read a managed VM cgroup: %q, %v", got, err)
	}
	for _, invalid := range []string{
		"0::/system.slice/other@" + id + ".service\n",
		"0::/system.slice/bbhyper-vm@bad.service\n",
		"0::/system.slice/bbhyper-vm@" + id + ".service/child.scope\n",
		"1:cpu:/system.slice/bbhyper-vm@" + id + ".service\n",
	} {
		if got, err := zfsDiskVMFromCgroup(invalid); err == nil || got != "" {
			t.Fatalf("accepted a different VM caller %q: %q, %v", invalid, got, err)
		}
	}
}

func TestZFSSystemDiskTransfersWithoutAPath(t *testing.T) {
	left, right := zfsTestSocket(t)
	source, err := os.CreateTemp(t.TempDir(), "descriptor-")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if err := sendVMDiskDescriptors(left, []*os.File{source}); err != nil {
		t.Fatal(err)
	}
	files, err := receiveVMDiskDescriptors(right, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer closeVMDataDiskFiles(files)
	received := files[0]
	flags, err := unix.FcntlInt(received.Fd(), unix.F_GETFD, 0)
	if err != nil || flags&unix.FD_CLOEXEC == 0 {
		t.Fatalf("the received descriptor can leak to child processes: %d, %v", flags, err)
	}
	if err := storage.CheckVMVolumeDevice(received, 1<<30); !errors.Is(err, storage.ErrVMVolumeChanged) {
		t.Fatalf("a regular file was accepted as an OpenZFS volume: %v", err)
	}
	if _, _, err := left.WriteMsgUnix([]byte{zfsDiskDescriptor}, unix.UnixRights(int(source.Fd()), int(source.Fd())), nil); err != nil {
		t.Fatal(err)
	}
	if unexpected, err := receiveVMDiskDescriptors(right, 1); err == nil {
		closeVMDataDiskFiles(unexpected)
		t.Fatal("received an ambiguous package of descriptors")
	}
}

func TestNativeQEMURawDiskWithExternalISO(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZVOL_QEMU_LOOP") != "1" {
		t.Skip("requires root on a disposable Linux host with QEMU and loop devices")
	}
	if os.Geteuid() != 0 {
		t.Fatal("the native block test requires root")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	dir := t.TempDir()
	data, err := os.Create(filepath.Join(dir, "loop.img"))
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()
	if err := data.Truncate(1 << 30); err != nil {
		t.Fatal(err)
	}
	result, err := exec.CommandContext(ctx, "losetup", "--find", "--show", data.Name()).CombinedOutput()
	if err != nil {
		t.Fatalf("set up disposable loop device: %v: %s", err, result)
	}
	loop := strings.TrimSpace(string(result))
	t.Cleanup(func() {
		if output, err := exec.Command("losetup", "-d", loop).CombinedOutput(); err != nil {
			t.Errorf("detach disposable loop device: %v: %s", err, output)
		}
	})
	device, err := os.OpenFile(loop, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	if err := lockZFSSystemDisk(ctx, device); err != nil {
		t.Fatal(err)
	}
	broker, client := zfsTestSocket(t)
	if err := sendVMDiskDescriptors(broker, []*os.File{device}); err != nil {
		t.Fatal(err)
	}
	files, err := receiveVMDiskDescriptors(client, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer closeVMDataDiskFiles(files)
	received := files[0]
	if err := storage.CheckVMVolumeDevice(received, 1<<30); err != nil {
		t.Fatal(err)
	}
	if err := device.Close(); err != nil {
		t.Fatal(err)
	}
	isoPath := filepath.Join(dir, "installer.iso")
	buildGuestISO(t, isoPath)
	iso, err := os.Open(isoPath)
	if err != nil {
		t.Fatal(err)
	}
	defer iso.Close()
	d := Definition{
		Version: ZFSVolumeVersion, ID: NewID(), Name: "Native system disk with ISO", VCPUs: 1, MemoryMiB: 192, DiskGiB: 1,
		ZFSVolume:   storage.VMVolumeRef{PoolGUID: "51", VolumeGUID: "52"},
		ExternalISO: ExternalISO{Store: "fixture", Path: "installer.iso", Revision: strings.Repeat("a", 64)},
	}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	legacy := d
	legacy.Version = Version
	if err := legacy.Validate(); err == nil {
		t.Fatal("the legacy definition version accepted a native volume")
	}
	socket := filepath.Join(dir, "qmp.sock")
	args, err := qemuArguments(d, filepath.Join(dir, "disk.qcow2"), socket, externalISODevicePath, "tcg")
	if err != nil {
		t.Fatal(err)
	}
	qemu, err := startQEMU(ctx, append(args, "-S"), iso, received)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		if qemu.ProcessState == nil {
			_ = qemu.Wait()
		}
	}()
	if err := received.Close(); err != nil {
		t.Fatal(err)
	}
	contender, err := os.OpenFile(loop, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer contender.Close()
	if err := unix.Flock(int(contender.Fd()), unix.LOCK_EX|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("QEMU does not hold exclusive access to the disk: %v", err)
	}
	for {
		if _, err := os.Lstat(socket); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
	limits := DiskLimits{ReadIOPS: 128}
	location := systemDiskLocation{volume: d.ZFSVolume.VolumeGUID}
	if err := setLiveDiskLimits(ctx, socket, location, limits, true); err != nil {
		t.Fatal(err)
	}
	awaitGuestSerial(t, ctx, serialSocketForMonitor(socket))
	if err := data.Truncate(2 << 30); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.CommandContext(ctx, "losetup", "-c", loop).CombinedOutput(); err != nil {
		t.Fatalf("grow disposable loop device: %v: %s", err, output)
	}
	if err := resizeLiveDisk(ctx, socket, location, 1<<30, 2<<30); err != nil {
		t.Fatal(err)
	}
	if err := withMonitor(ctx, socket, func(monitor *qmp) error { return monitor.call("quit", nil) }); err != nil {
		t.Fatal(err)
	}
	if err := qemu.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(contender.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatalf("QEMU retained the disk lock after shutdown: %v", err)
	}
}

func zfsTestSocket(t *testing.T) (server, client *net.UnixConn) {
	t.Helper()
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(t.TempDir(), "disk.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err = net.DialUnix("unix", nil, listener.Addr().(*net.UnixAddr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	server, err = listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	deadline := time.Now().Add(10 * time.Second)
	if err := server.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := client.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	return server, client
}

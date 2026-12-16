package cluster

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"virtualization-platform/storage-engine"
)

// Only expose the verified, disposable fixture zvol. The virtual machine has
// no network interface, host mounts, controller certificates or quorum keys.
func startVirtualWriter(t *testing.T, ctx context.Context, disk *os.File, lab string) func() (uint64, error) {
	t.Helper()
	if !filepath.IsAbs(lab) || storage.CheckVMVolumeDevice(disk, 1<<30) != nil {
		t.Fatal("invalid source fixture")
	}
	cmd := exec.CommandContext(ctx, "qemu-system-x86_64", "-machine", "pc,accel=kvm", "-m", "512", "-nodefaults", "-display", "none", "-no-reboot", "-serial", "stdio",
		"-kernel", filepath.Join(lab, "kernel"), "-initrd", filepath.Join(lab, "initrd"), "-append", "console=ttyS0 quiet panic=1",
		"-smbios", "type=1,serial=BBHLAB-HA", "-add-fd", "fd=3,set=1",
		"-blockdev", `{"driver":"raw","node-name":"data","read-only":false,"file":{"driver":"host_device","filename":"/dev/fdset/1"}}`,
		"-device", "nvme,drive=data,serial=BBHLAB-ZVOL")
	cmd.ExtraFiles = []*os.File{disk}
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ready, done := make(chan struct{}), make(chan struct{})
	var seq uint64
	var readErr error
	go func() {
		defer close(done)
		lines := bufio.NewScanner(out)
		for lines.Scan() {
			line := lines.Text()
			if !strings.HasPrefix(line, "BBH_SYNCED ") {
				t.Log(line)
				continue
			}
			// A hard stop may truncate the last serial message.
			if !strings.HasSuffix(line, " DONE") {
				continue
			}
			var n uint64
			if _, err := fmt.Sscanf(line, "BBH_SYNCED %d DONE", &n); err != nil || n != seq+1 {
				readErr = errors.New("source acknowledgement out of order")
				return
			}
			seq = n
			if seq == 3 {
				close(ready)
			}
		}
		readErr = lines.Err()
	}()
	stop := sync.OnceValues(func() (uint64, error) {
		kill := cmd.Process.Kill()
		<-done
		wait := cmd.Wait()
		var exit *exec.ExitError
		if !errors.As(wait, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			return seq, fmt.Errorf("unexpected source exit: %v", wait)
		}
		return seq, errors.Join(kill, readErr)
	})
	select {
	case <-ready:
		t.Log("BBH_VIRTUAL_HA_SOURCE_WRITING")
	case <-done:
		_, err := stop()
		t.Fatal("source stopped before fencing", err)
	case <-time.After(22 * time.Second):
		_, err := stop()
		t.Fatal("source startup timeout", err)
	}
	return stop
}

package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"virtualization-platform/backup-engine"
)

type liveRestoreHooks struct {
	before func(string) error
	ready  func(string) error
}

func LiveRestore(ctx context.Context, p *backup.Point, target string) error {
	var vm Definition
	if err := json.Unmarshal(p.Manifest.Definition, &vm); err != nil {
		return err
	}
	if vm.Validate() != nil || vm.ID != p.Manifest.VMID || vm.SystemDiskBytes() != p.Manifest.VirtualBytes ||
		vm.DataDisks != (VMDataDisks{}) || vm.GuestFirmware.NeedsHostSupport() || vm.DiskBus == DiskBusSATA || vm.NestedVirtualization || vm.ModernCPU {
		return errors.New("live restore requires one indexed BIOS VirtIO disk and a portable CPU")
	}
	return runLiveRestore(ctx, p, target, vm.VCPUs, vm.MemoryMiB, 0, liveRestoreHooks{
		ready: func(dir string) error {
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"state": "independent", "disk": filepath.Join(target, "disk.qcow2"), "serial": filepath.Join(dir, "serial"), "qmp": filepath.Join(dir, "qmp")})
		}})
}

// Only a successfully detached image receives the final filename. Partial
// images can be reopened exclusively with the original manifest.
func runLiveRestore(ctx context.Context, p *backup.Point, target string, cpu uint, ram uint64, speed int64, hooks liveRestoreHooks) error {
	if !filepath.IsAbs(target) || filepath.Clean(target) != target || len(target) > 86 || !ValidMediaDigest(p.SHA256) {
		return errors.New("use a short absolute recovery directory")
	}
	if err := os.Mkdir(target, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	root, err := os.OpenFile(target, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer root.Close()
	st, err := root.Stat()
	if err != nil || st.Mode().Perm() != 0700 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errors.New("restore directory must be private and owned by the operator")
	}
	if err = syscall.Flock(int(root.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	join := func(s string) string { return filepath.Join(target, s) }
	partial := "pending-" + p.SHA256 + ".qcow2"
	names, err := root.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, name := range names {
		info, e := os.Lstat(join(name))
		if e != nil {
			return e
		}
		if name == partial && info.Mode().IsRegular() && info.Sys().(*syscall.Stat_t).Nlink == 1 {
			continue
		}
		if name == "run" && info.IsDir() {
			for _, s := range []string{"serial", "qmp", "source"} {
				path := filepath.Join(target, "run", s)
				if fi, e := os.Lstat(path); e == nil && fi.Mode()&os.ModeSocket != 0 {
					if e = os.Remove(path); e != nil {
						return e
					}
				}
			}
			if err = os.Remove(join(name)); err != nil {
				return err
			}
			continue
		}
		return errors.New("use an empty directory or the pending restore for the exact same point")
	}
	return p.WithDiskReader(ctx, "", func(src io.ReaderAt, size uint64) (result error) {
		if _, e := os.Lstat(join(partial)); errors.Is(e, os.ErrNotExist) {
			create := exec.CommandContext(ctx, "qemu-img", "create", "-q", "-f", "qcow2", "-u", "-F", "raw", "-b", "nbd+unix:///?socket=source", partial, fmt.Sprint(size))
			create.Dir = target
			if out, e := create.CombinedOutput(); e != nil {
				return fmt.Errorf("create overlay: %w %s", e, out)
			}
		} else if e != nil {
			return e
		}
		work := join("run")
		if e := os.Mkdir(work, 0700); e != nil {
			return e
		}
		disk, e := os.OpenFile(join(partial), os.O_RDWR|syscall.O_NOFOLLOW, 0)
		if e != nil {
			return e
		}
		defer disk.Close()
		listener, e := net.Listen("unix", filepath.Join(work, "source"))
		if e != nil {
			return e
		}
		defer listener.Close()
		if os.Geteuid() == 0 {
			if e = os.Chown(filepath.Join(work, "source"), 65534, 65534); e != nil {
				return e
			}
			if e = os.Chown(work, 65534, 65534); e != nil {
				return e
			}
		}
		transfer, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			conn, err := listener.Accept()
			if err == nil {
				err = serveRestoreDisk(transfer, conn, src, size)
			}
			done <- err
			close(done)
		}()
		defer func() { cancel(); listener.Close(); <-done }()
		// Explicit graph prevents the image header from choosing an external path.
		cmd := exec.CommandContext(ctx, "qemu-system-x86_64", "-machine", "q35,accel=kvm:tcg", "-nodefaults", "-display", "none", "-nic", "none",
			"-smp", fmt.Sprint(cpu), "-m", fmt.Sprint(ram), "-qmp", "unix:qmp,server=on,wait=off", "-serial", "unix:serial,server=on,wait=off",
			"-blockdev", "driver=nbd,node-name=source,server.type=unix,server.path=source,read-only=on",
			"-add-fd", "fd=3,set=3", "-blockdev", "driver=qcow2,node-name=active,file.driver=file,file.filename=/dev/fdset/3,backing=source",
			"-device", "virtio-blk-pci,drive=active,bootindex=1", "-S", "-no-reboot")
		if os.Geteuid() == 0 {
			// Enter the protected working directory before dropping credentials.
			// Only the open overlay descriptor is handed to the guest process.
			args := []string{"--reuid=65534", "--regid=65534", "--clear-groups", "--no-new-privs", "--pdeathsig", "KILL", cmd.Path}
			if device, err := os.Stat("/dev/kvm"); err == nil && device.Sys().(*syscall.Stat_t).Gid != 0 {
				args[2] = fmt.Sprintf("--groups=%d", device.Sys().(*syscall.Stat_t).Gid)
			}
			cmd = exec.CommandContext(ctx, "setpriv", append(args, cmd.Args[1:]...)...)
		}
		cmd.Args = append(cmd.Args, "-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny")
		cmd.Dir = work
		cmd.ExtraFiles = []*os.File{disk}
		cmd.Stderr = os.Stderr
		// The death signal follows the creating Linux thread, even while
		// other Go scheduler threads remain alive.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
		if err = cmd.Start(); err != nil {
			return err
		}
		exited := make(chan error, 1)
		go func() { exited <- cmd.Wait(); close(exited) }()
		defer func() {
			if result != nil {
				select {
				case e := <-exited:
					result = errors.Join(result, fmt.Errorf("restore process exited: %v", e))
				case <-time.After(300 * time.Millisecond):
				}
				select {
				case e := <-done:
					result = errors.Join(result, fmt.Errorf("restore source closed: %v", e))
				default:
				}
			}
			cmd.Process.Kill()
			<-exited
		}()
		monitor := func(f func(*qmp) error) error { return withMonitor(ctx, filepath.Join(work, "qmp"), f) }
		for i := 0; i < 200; i++ {
			if _, err = os.Stat(filepath.Join(work, "qmp")); err == nil {
				break
			}
			select {
			case e := <-exited:
				return errors.Join(errors.New("restore guest exited during startup"), e)
			case <-time.After(50 * time.Millisecond):
			}
		}
		if err = monitor(func(m *qmp) error {
			if err := m.callWith("block-stream", map[string]any{"device": "active", "job-id": "recover", "auto-dismiss": false, "speed": speed}, nil); err != nil {
				return err
			}
			return m.call("cont", nil)
		}); err != nil {
			return fmt.Errorf("start stream: %w", err)
		}
		if hooks.before != nil {
			if err = hooks.before(work); err != nil {
				return err
			}
		}
		for {
			var jobs []diskMirrorJob
			if err = monitor(func(m *qmp) error { return m.call("query-jobs", &jobs) }); err != nil {
				return err
			}
			if len(jobs) != 1 || jobs[0].ID != "recover" || jobs[0].Error != "" {
				return fmt.Errorf("materialization not confirmed: %+v", jobs)
			}
			if jobs[0].Status == "concluded" {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
		if err = monitor(func(m *qmp) error {
			if err := m.callWith("job-dismiss", map[string]string{"id": "recover"}, nil); err != nil {
				return err
			}
			var nodes []struct {
				Name  string `json:"node-name"`
				Depth int    `json:"backing_file_depth"`
			}
			if err := m.call("query-named-block-nodes", &nodes); err != nil {
				return err
			}
			for _, n := range nodes {
				if n.Name == "active" && n.Depth == 0 {
					return m.callWith("blockdev-del", map[string]string{"node-name": "source"}, nil)
				}
			}
			return errors.New("restore disk still has a backing dependency")
		}); err != nil {
			return err
		}
		listener.Close()
		cancel()
		<-done
		if err = os.Rename(join(partial), join("disk.qcow2")); err != nil {
			return err
		}
		if err = root.Sync(); err != nil {
			return err
		}
		if hooks.ready != nil {
			if err = hooks.ready(work); err != nil {
				return err
			}
		}
		return <-exited
	})
}

package compute

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestNativeGuestFilesystemSnapshot(t *testing.T) {
	image := os.Getenv("BBHYPER_TEST_FILESYSTEM_GUEST")
	if image == "" {
		t.Skip("requires a guest fixture with a mounted ext4 test disk")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	paths, err := os.MkdirTemp("", "bbh-fs-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(paths)
	raw := filepath.Join(paths, "data.raw")
	disk := filepath.Join(paths, "disk.qcow2")
	monitor := filepath.Join(paths, "qmp.sock")
	run := func(name string, args ...string) {
		t.Helper()
		if output, err := exec.CommandContext(ctx, name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", name, err, output)
		}
	}
	run(imageTool, "create", "-f", "raw", raw, "1G")
	run("mkfs.ext4", "-F", "-q", raw)
	run(imageTool, "convert", "-f", "raw", "-O", "qcow2", raw, disk)
	vm := Definition{Version: Version, ID: NewID(), Name: "Filesystem snapshot fixture",
		VCPUs: 1, MemoryMiB: 384, DiskGiB: 1, GuestAgentEnabled: true}
	args, err := qemuArguments(vm, disk, monitor, image, "tcg")
	if err != nil {
		t.Fatal(err)
	}
	serial := slices.Index(args, "-serial")
	if serial < 0 {
		t.Fatal("QEMU arguments did not contain a serial console")
	}
	console := filepath.Join(paths, "boot.log")
	args[serial+1] = "file:" + console
	guest, err := startQEMU(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	exit := make(chan error, 1)
	go func() {
		exit <- guest.Wait()
		close(exit)
	}()
	defer func() {
		_ = guest.Process.Kill()
		<-exit
		if t.Failed() {
			output, err := os.ReadFile(console)
			if err == nil && len(output) > 0 {
				t.Logf("guest serial console:\n%s", output)
			}
		}
	}()

	ready, stop := context.WithTimeout(ctx, 40*time.Second)
	defer stop()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	socket := guestAgentSocket(monitor)
	for {
		if err = withManagedGuestAgent(ready, socket, func(agent *guestAgent) error {
			return agent.call("guest-ping", nil, nil)
		}); err == nil {
			break
		}
		select {
		case <-ready.Done():
			t.Fatalf("guest agent did not respond: %v", err)
		case <-ticker.C:
		}
	}

	operation := NewID()
	if err := captureGuestFilesystemSnapshot(ctx, paths, monitor, vm.systemDiskLocation(disk), vm, operation, ""); err != nil {
		t.Fatalf("capture and thaw a guest snapshot: %v", err)
	}
	if err := captureGuestFilesystemSnapshot(ctx, paths, monitor, vm.systemDiskLocation(disk), vm, operation, ""); err != nil {
		t.Fatalf("retry the confirmed snapshot: %v", err)
	}
	receipt, err := readFilesystemCaptureReceipt(paths, operation)
	if err != nil || receipt.ID == "" {
		t.Fatalf("verify the QEMU snapshot identity: %+v, %v", receipt, err)
	}
	if err := os.Remove(filepath.Join(paths, filesystemSnapshotReceipt(operation))); err != nil {
		t.Fatal(err)
	}
	if err := captureGuestFilesystemSnapshot(ctx, paths, monitor, vm.systemDiskLocation(disk), vm, operation, ""); err != nil {
		t.Fatalf("recreate a lost receipt from the committed capture: %v", err)
	}
	if recovered, err := readFilesystemCaptureReceipt(paths, operation); err != nil || recovered != receipt {
		t.Fatalf("snapshot identity changed on retry: %+v, %v", recovered, err)
	}
	wrongVM := vm
	wrongVM.ID = NewID()
	if err := captureGuestFilesystemSnapshot(ctx, paths, monitor, wrongVM.systemDiskLocation(disk), wrongVM, NewID(), ""); !errors.Is(err, errFilesystemSnapshotUnavailable) {
		t.Fatalf("snapshot did not require the expected VM identity: %v", err)
	}
	if os.Getenv("BBHYPER_TEST_FILESYSTEM_ROTATION") == "1" {
		verifyFixtureSnapshotRotation(t, ctx, vm, paths, monitor, disk, operation)
	}

	// Expire the request after QGA has positively confirmed the freeze.
	// A canceled outer context must not prevent the independent thaw.
	timed, cancelTimed := context.WithTimeout(ctx, 3*time.Second)
	reachedFreeze := false
	err = withFrozenGuestFilesystems(timed, paths, monitor, NewID(), "", func(work context.Context) error {
		reachedFreeze = true
		<-work.Done()
		return work.Err()
	})
	cancelTimed()
	if !reachedFreeze || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("snapshot did not reach the deadline while frozen: %v", err)
	}
	if err := withManagedGuestAgent(ctx, socket, func(agent *guestAgent) error {
		requireFixtureFreezeStatus(t, agent, "thawed")
		return verifyRestoreApplication(ctx, agent, "/bin/write-test-filesystem", nil)
	}); err != nil {
		t.Fatalf("guest write after deadline: %v", err)
	}
	t.Log("BBHYPER_GUEST_THAW_AFTER_TIMEOUT_OK")

	request, abort := context.WithCancel(ctx)
	defer abort()
	err = withFrozenGuestFilesystems(request, paths, monitor, NewID(), "", func(work context.Context) error {
		abort()
		return work.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("snapshot did not reach cancellation: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths, guestFilesystemRecord)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("filesystem intent remained after cancellation: %v", err)
	}
	killFixtureSnapshotWorker(t, ctx, paths, monitor)

	cleanup, finish := context.WithTimeout(ctx, 6*time.Second)
	defer finish()
	err = withManagedGuestAgent(cleanup, socket, func(agent *guestAgent) error {
		requireFixtureFreezeStatus(t, agent, "thawed")
		return verifyRestoreApplication(cleanup, agent, "/bin/write-test-filesystem", nil)
	})
	if err != nil {
		t.Fatalf("thaw after cancel and write to the guest: %v", err)
	}
	if !tryGuestAgentShutdown(ctx, vm, monitor) {
		t.Fatal("guest did not accept shutdown")
	}
	select {
	case err := <-exit:
		if err != nil {
			t.Fatalf("QEMU exit after shutdown: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("guest did not stop")
	}

	saved := filepath.Join(paths, "snapshot.raw")
	run(imageTool, "convert", "-f", "qcow2", "-l", "snapshot.name="+filesystemSnapshotName(operation), "-O", "raw", disk, saved)
	run(imageTool, "convert", "-f", "qcow2", "-O", "raw", disk, raw)
	for _, proof := range []struct{ path, want string }{{saved, "before snapshot"}, {raw, "after snapshot"}} {
		output, err := exec.CommandContext(ctx, "debugfs", "-R", "cat /proof", proof.path).Output()
		if err != nil || strings.TrimSpace(string(output)) != proof.want {
			t.Fatalf("check filesystem %s: got %q, want %q (%v)", filepath.Base(proof.path), output, proof.want, err)
		}
	}
	if os.Getenv("BBHYPER_TEST_FILESYSTEM_EXPORTS") == "1" {
		verifyFixtureSnapshotConversions(t, ctx, vm, paths, disk, operation)
	}
}

func verifyFixtureSnapshotRotation(t *testing.T, ctx context.Context, vm Definition, directory, monitor, disk, manual string) {
	t.Helper()
	plan := NewID()
	first := filesystemSnapshotJob{vm: vm.ID, plan: plan, operation: NewID(), keep: 2}
	second := filesystemSnapshotJob{vm: vm.ID, plan: plan, operation: NewID(), keep: 2}
	other := filesystemSnapshotJob{vm: vm.ID, plan: NewID(), operation: NewID(), keep: 1}
	third := filesystemSnapshotJob{vm: vm.ID, plan: plan, operation: NewID(), keep: 2}
	run := func(job filesystemSnapshotJob) error {
		rotation, err := reserveFilesystemRotation(directory, job)
		if err != nil || rotation.Complete {
			return err
		}
		return rotateGuestFilesystemSnapshots(ctx, directory, monitor, "", vm.systemDiskLocation(disk), vm, job, rotation)
	}
	for _, job := range []filesystemSnapshotJob{first, second, other} {
		if err := run(job); err != nil {
			t.Fatalf("capture planned snapshot %s: %v", job.operation, err)
		}
	}
	adopt := third
	adopt.operation = manual
	if err := run(adopt); err == nil {
		t.Fatal("retention adopted a manual snapshot")
	}
	if _, err := reserveFilesystemRotation(directory, third); err != nil {
		t.Fatal(err)
	}
	if err := captureGuestFilesystemSnapshot(ctx, directory, monitor, vm.systemDiskLocation(disk), vm, third.operation, ""); err != nil {
		t.Fatalf("confirm the newest generation before simulating a lost reply: %v", err)
	}
	if err := run(third); err != nil {
		t.Fatalf("resume retention from a confirmed generation: %v", err)
	}
	if _, err := os.Stat(filepath.Join(directory, snapshotStatePrefix+first.operation)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired snapshot retained host state: %v", err)
	}
	for _, generation := range []string{second.operation, third.operation, other.operation, manual} {
		if _, err := readGuestFilesystemState(directory, vm.ID, generation); err != nil {
			t.Fatalf("retention removed generation %s state: %v", generation, err)
		}
	}
	if err := run(first); err != nil {
		t.Fatalf("retry an already completed generation: %v", err)
	}
	first.keep = 1
	if err := run(first); err == nil {
		t.Fatal("retention accepted a changed policy for an existing operation")
	}
	identity, err := guestFilesystemSocketIdentity(monitor)
	if err != nil {
		t.Fatal(err)
	}
	err = withGuestFilesystemDisk(ctx, monitor, vm.systemDiskLocation(disk), vm.ID, identity, func(_ *qmp, medium blockMedium) error {
		got := make([]string, 0, len(medium.Image.Snapshots))
		for _, snapshot := range medium.Image.Snapshots {
			got = append(got, snapshot.Name)
		}
		want := []string{filesystemSnapshotName(manual), filesystemSnapshotName(second.operation),
			filesystemSnapshotName(third.operation), filesystemSnapshotName(other.operation)}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			return fmt.Errorf("retained %v, want %v", got, want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func verifyFixtureSnapshotConversions(t *testing.T, ctx context.Context, vm Definition, directory, disk, operation string) {
	t.Helper()
	file, info, err := openImportDisk(disk)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := inspectImportDisk(ctx, []*os.File{file}, "qcow2", importSource, importSource); err == nil {
		t.Fatal("external import accepted internal snapshots")
	}
	before, err := inspectConversionDisk(ctx, []*os.File{file}, "qcow2", importSource, importSource, true)
	if err != nil || len(before.Snapshots) == 0 {
		t.Fatalf("read the original snapshot catalog: %v", err)
	}
	source := diskConverterInput(file, info)
	source.managedSnapshots = true
	converted, err := convertOpenDisk(ctx, source, vm.SystemDiskBytes(), filepath.Join(directory, "backup.qcow2"))
	if err != nil || converted.VirtualBytes != vm.SystemDiskBytes() {
		t.Fatalf("managed backup conversion: %+v, %v", converted, err)
	}
	export, err := os.CreateTemp(directory, "export-*.vmdk")
	if err != nil {
		t.Fatal(err)
	}
	defer export.Close()
	size, err := exportSystemDisk(ctx, vm, source, export)
	if err != nil || size != vm.SystemDiskBytes() {
		t.Fatalf("managed VMDK export: %d, %v", size, err)
	}
	if err := os.Chmod(disk, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(disk, 65534, 65534); err != nil {
		t.Fatal(err)
	}
	if err := unix.Fstat(int(file.Fd()), &source.info); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(directory, "restored.qcow2")
	restored, err := restoreGuestFilesystemView(ctx, directory, source, vm.SystemDiskBytes(), vm.ID, operation, target)
	if err != nil || restored.VirtualBytes != vm.SystemDiskBytes() {
		t.Fatalf("restore the selected snapshot: %+v, %v", restored, err)
	}
	raw := filepath.Join(directory, "restored.raw")
	if output, err := exec.CommandContext(ctx, imageTool, "convert", "-f", "qcow2", "-O", "raw", target, raw).CombinedOutput(); err != nil {
		t.Fatalf("read restored disk: %v: %s", err, output)
	}
	output, err := exec.CommandContext(ctx, "debugfs", "-R", "cat /proof", raw).Output()
	if err != nil || strings.TrimSpace(string(output)) != "before snapshot" {
		t.Fatalf("restore selected the wrong generation: %q, %v", output, err)
	}
	if _, err := restoreGuestFilesystemView(ctx, directory, source, vm.SystemDiskBytes(), vm.ID, operation, target); !errors.Is(err, os.ErrExist) {
		t.Fatalf("restore did not protect the existing destination: %v", err)
	}
	unknown := filepath.Join(directory, "unknown.qcow2")
	if _, err := restoreGuestFilesystemView(ctx, directory, source, vm.SystemDiskBytes(), vm.ID, NewID(), unknown); !errors.Is(err, errFilesystemRestoreGeneration) {
		t.Fatalf("restore did not require a recorded snapshot: %v", err)
	}
	if _, err := os.Lstat(unknown); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a failed restore left a destination: %v", err)
	}
	var after unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &after); err != nil {
		t.Fatal(err)
	}
	if after.Uid != source.info.Uid || importDiskRevision(after) != importDiskRevision(source.info) {
		t.Fatal("snapshot restore changed the original VM disk")
	}
	if err := os.Chown(disk, 0, 0); err != nil {
		t.Fatal(err)
	}
	image, err := inspectConversionDisk(ctx, []*os.File{file}, "qcow2", importSource, importSource, true)
	if err != nil || !reflect.DeepEqual(image.Snapshots, before.Snapshots) {
		t.Fatalf("the managed source's snapshots changed after conversion: %v", err)
	}
}

func killFixtureSnapshotWorker(t *testing.T, ctx context.Context, dir, monitor string) {
	t.Helper()
	operation := NewID()
	environment := []string{
		"BBHYPER_TEST_FILESYSTEM_WORKER_DIR=" + dir,
		"BBHYPER_TEST_FILESYSTEM_MONITOR=" + monitor,
		"BBHYPER_TEST_FILESYSTEM_OPERATION=" + operation,
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const workerTest = "-test.run=^TestGuestFilesystemWorkerProcess$"
	systemd := os.Getenv("BBHYPER_TEST_FILESYSTEM_SYSTEMD") == "1"
	unit := "bbhyper-test-fs-recovery-" + operation
	cmd := exec.CommandContext(ctx, executable, workerTest)
	cmd.Env = append(os.Environ(), environment...)
	if systemd {
		args := []string{"--quiet", "--wait", "--pipe", "--collect", "--unit=" + unit,
			"-p", "Type=oneshot", "-p", "TimeoutStartSec=24s", "-p", "TimeoutStopSec=15s",
			"-p", "ExecStopPost=" + executable + " -test.run=^TestGuestFilesystemRecoveryProcess$"}
		for _, setting := range environment {
			args = append(args, "--setenv="+setting)
		}
		cmd = exec.CommandContext(ctx, "/usr/bin/systemd-run", append(args, "--", executable, workerTest)...)
		defer func() {
			stop, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = exec.CommandContext(stop, "/usr/bin/systemctl", "stop", unit).Run()
		}()
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	frozen := make(chan bool, 1)
	go func() {
		reader := bufio.NewScanner(stdout)
		for reader.Scan() {
			if reader.Text() == "GUEST_FILESYSTEM_FROZEN" {
				frozen <- true
				return
			}
		}
		frozen <- false
	}()
	defer func() {
		_ = cmd.Process.Kill()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	}()
	deadline := time.NewTimer(9 * time.Second)
	defer deadline.Stop()
	select {
	case ready := <-frozen:
		if !ready {
			t.Fatal("snapshot worker exited before freezing")
		}
	case <-deadline.C:
		t.Fatal("snapshot worker did not report freeze")
	}
	kill := cmd.Process.Kill
	if systemd {
		kill = exec.CommandContext(ctx, "/usr/bin/systemctl", "kill", "--kill-whom=main", "--signal=KILL", unit).Run
	}
	if err := kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("the snapshot worker unexpectedly reported success after it was killed")
	}
	if systemd {
		if _, err := os.Stat(filepath.Join(dir, guestFilesystemRecord)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("systemd cleanup left the snapshot intent behind: %v", err)
		}
		return
	}

	cleanup, finish := context.WithTimeout(ctx, 7*time.Second)
	defer finish()
	if err := recoverGuestFilesystems(cleanup, dir, monitor, NewID()); !errors.Is(err, errGuestFilesystemInUse) {
		t.Fatalf("a different operation was allowed to recover the guest: %v", err)
	}
	if err := withManagedGuestAgent(cleanup, guestAgentSocket(monitor), func(agent *guestAgent) error {
		requireFixtureFreezeStatus(t, agent, "frozen")
		return nil
	}); err != nil {
		t.Fatalf("verify state before recovery: %v", err)
	}
	if err := recoverGuestFilesystems(cleanup, dir, monitor, operation); err != nil {
		t.Fatalf("recover filesystems after killing the worker: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, guestFilesystemRecord)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery left the applied intent behind: %v", err)
	}
}

func TestGuestFilesystemWorkerProcess(t *testing.T) {
	dir := os.Getenv("BBHYPER_TEST_FILESYSTEM_WORKER_DIR")
	if dir == "" {
		t.Skip("requires the native snapshot recovery test")
	}
	err := withFrozenGuestFilesystems(t.Context(), dir, os.Getenv("BBHYPER_TEST_FILESYSTEM_MONITOR"),
		os.Getenv("BBHYPER_TEST_FILESYSTEM_OPERATION"), "", func(ctx context.Context) error {
			fmt.Fprintln(os.Stdout, "GUEST_FILESYSTEM_FROZEN")
			<-ctx.Done()
			return ctx.Err()
		})
	t.Fatalf("snapshot worker expected to be killed: %v", err)
}

func TestGuestFilesystemRecoveryProcess(t *testing.T) {
	dir := os.Getenv("BBHYPER_TEST_FILESYSTEM_WORKER_DIR")
	if dir == "" {
		t.Skip("requires the native systemd snapshot recovery test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	if err := recoverGuestFilesystems(ctx, dir, os.Getenv("BBHYPER_TEST_FILESYSTEM_MONITOR"),
		os.Getenv("BBHYPER_TEST_FILESYSTEM_OPERATION")); err != nil {
		t.Fatal(err)
	}
}

func TestGuestFilesystemRecoveryRejectsReplacementSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "bbh-fs-recovery-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "agent.sock")
	address := &net.UnixAddr{Name: socket, Net: "unix"}
	first, err := net.ListenUnix("unix", address)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	identity, err := guestFilesystemSocketIdentity(socket)
	if err != nil {
		t.Fatal(err)
	}
	operation := NewID()
	intent := guestFilesystemIntent{Operation: operation, Socket: identity, Invocation: strings.Repeat("a", 32)}
	if err := writePrivateJobRecord(dir, guestFilesystemRecord, intent); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	replacement, err := net.ListenUnix("unix", address)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := thawGuestFilesystemsLocked(ctx, dir, socket, operation); !errors.Is(err, errGuestFilesystemStale) {
		t.Fatalf("recovery attempted to use a replacement socket: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, guestFilesystemRecord)); err != nil {
		t.Fatalf("recovery discarded the original guest's intent: %v", err)
	}
	if os.Geteuid() == 0 {
		if err := reconcileGuestFilesystemIntent(ctx, dir, filepath.Join(dir, "qmp.sock"), strings.Repeat("b", 32)); err != nil {
			t.Fatalf("reconcile the original, terminated VM invocation: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, guestFilesystemRecord)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("an intent survived its QEMU invocation: %v", err)
		}
	}
}

func requireFixtureFreezeStatus(t *testing.T, agent *guestAgent, wanted string) {
	t.Helper()
	var status string
	if err := agent.call("guest-fsfreeze-status", nil, &status); err != nil || status != wanted {
		t.Fatalf("guest filesystem status %q, want %q: %v", status, wanted, err)
	}
}

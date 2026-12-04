package compute

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"virtualization-platform/backup-engine"
)

func TestDecodeBackupBitmap(t *testing.T) {
	const diskBytes = 2*backupBitmapGranularity + 512
	valid := `[{"offset":0,"length":65536,"type":0},{"offset":65536,"length":66048,"type":1}]`
	dirty, err := decodeBackupBitmap(strings.NewReader(valid), diskBytes)
	if err != nil || !slices.Equal(dirty, []backup.DiskRange{{Offset: 65536, Length: 66048}}) {
		t.Fatalf("read bitmap: %v, %v", dirty, err)
	}
	for _, invalid := range []string{
		`[]`,
		`[{"offset":0,"length":131584}]`,
		`[{"length":131584,"type":0}]`,
		`[{"offset":65536,"length":66048,"type":1}]`,
		`[{"offset":0,"length":131584,"type":2}]`,
		`[{"offset":0,"length":131585,"type":0}]`,
		`[{"offset":0,"length":65536,"type":0}]`,
		`[{"offset":0,"length":1,"type":0},{"offset":1,"length":131583,"type":0}]`,
		valid + "[]",
	} {
		if _, err := decodeBackupBitmap(strings.NewReader(invalid), diskBytes); err == nil {
			t.Errorf("accepted invalid bitmap: %s", invalid)
		}
	}
}

func TestNativeBackupBitmapView(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_DISK_IMPORT") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux node with QEMU, nbdinfo and Bubblewrap")
	}
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "system.qcow2")
	const capacity = 16 << 20
	const marker = "bbh-native-test"
	if output, err := exec.CommandContext(ctx, imageTool, "create", "-f", "qcow2", path, "16M").CombinedOutput(); err != nil {
		t.Fatalf("create test disk: %s (%v)", output, err)
	}
	if err := os.Chown(path, 65534, 65534); err != nil {
		t.Fatal(err)
	}
	file, stat, err := openImportDisk(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	disk := diskConverterInput(file, stat)
	sandbox := diskToolSandbox{credential: backupDiskOwner(disk)}
	if _, err := sandbox.image(ctx, []*os.File{file}, "bitmap", "--add", "--enable",
		"-g", "65536", "-f", "qcow2", importSource, marker); err != nil {
		t.Fatalf("create bitmap as VM disk owner: %v", err)
	}
	if output, err := exec.CommandContext(ctx, "/usr/bin/qemu-io", "-f", "qcow2", "-c",
		"write -P 23 2M 64k", path).CombinedOutput(); err != nil {
		t.Fatalf("write changed blocks: %s (%v)", output, err)
	}
	view, err := openBackupDiskView(ctx, disk, marker)
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	dirty, err := view.ranges(marker, capacity)
	if err != nil || !slices.Equal(dirty, []backup.DiskRange{{Offset: 2 << 20, Length: 64 << 10}}) {
		t.Fatalf("read on-disk changed blocks: %v, %v", dirty, err)
	}
	reader, err := openBackupNBD(ctx, view.socket, capacity)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	result := make([]byte, 2*backupBitmapGranularity)
	if _, err := reader.ReadAt(result, (2<<20)-backupBitmapGranularity); err != nil {
		t.Fatal(err)
	}
	want := make([]byte, len(result))
	copy(want[backupBitmapGranularity:], bytes.Repeat([]byte{23}, backupBitmapGranularity))
	if !bytes.Equal(result, want) {
		t.Fatal("NBD bytes differ from the expected clean and changed blocks")
	}
}

func TestNativeScheduledBackupCBT(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_CBT_JOB_DISPOSABLE") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux node with systemd, QEMU, nbdinfo and Bubblewrap")
	}
	ctx := t.Context()
	if !backupCBTAvailable() {
		t.Fatal("QEMU backup tools are unavailable")
	}
	definitions, state, archive := t.TempDir(), t.TempDir(), t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Chmod(archive, 0700))
	must(backup.Initialize(archive))
	repository, err := backup.OpenRepository(archive)
	must(err)
	defer repository.Close()

	vm := Definition{Version: Version, ID: NewID(), Name: "Offline CBT fixture", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1}
	must(Save(definitions, vm))
	private := filepath.Join(state, "private", "bbhyper-guest-"+vm.ID)
	must(os.MkdirAll(private, 0700))
	systemDisk := filepath.Join(private, "disk.qcow2")
	run := func(command string, args ...string) {
		t.Helper()
		if output, err := exec.CommandContext(ctx, command, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %s (%v)", command, args, output, err)
		}
	}
	run(imageTool, "create", "-f", "qcow2", systemDisk, "1G")
	must(os.Chmod(systemDisk, 0600))
	must(os.Chown(systemDisk, 65534, 65534))
	namespace, err := repository.CheckpointNamespace()
	must(err)
	prefix := "bbh-cbt-" + namespace + "-"

	create := func(id, mode, base string) backup.RecoveryPoint {
		t.Helper()
		point, err := backupLocalVMRevision(ctx, repository, vm.ID, id, definitions, state, vm.Revision())
		must(err)
		info := point.Manifest.ChunkedDisk
		if info == nil || info.Mode != mode || info.BasePointID != base || info.SourceIdentity == "" || info.StoredBytes == 0 {
			t.Fatalf("unexpected backup checkpoint: %+v", point.Manifest)
		}
		return point
	}
	checkBitmaps := func(current, retired string) {
		t.Helper()
		file, stat, err := openImportDisk(systemDisk)
		must(err)
		defer file.Close()
		image, err := inspectBackupQCOW2(ctx, diskConverterInput(file, stat))
		must(err)
		if !hasBackupBitmap(image, prefix+current) || retired != "" && hasBackupBitmap(image, prefix+retired) {
			t.Fatalf("unexpected QEMU bitmaps: %+v", image.FormatSpecific.Data.Bitmaps)
		}
	}
	checkTracking := func(want string) {
		t.Helper()
		report, err := readBackupTracking(ctx, vm, definitions, state)
		must(err)
		if !report.Valid(vm.ID) || report.State != want {
			t.Fatalf("tracking state is %+v, want %s", report, want)
		}
	}
	restore := func(candidate backup.RecoveryPoint, name string) {
		t.Helper()
		point, err := repository.OpenPoint(candidate.Manifest.ID)
		must(err)
		defer point.Close()
		must(point.Verify(ctx))
		target := filepath.Join(state, name+".qcow2")
		_, err = RestoreLocalBackupDisk(ctx, point, target)
		must(err)
		run(imageTool, "compare", "-f", "qcow2", "-F", "qcow2", systemDisk, target)
	}

	checkTracking(BackupTrackingUnconfigured)
	first := create(NewID(), backup.FullDiskBackup, "")
	checkBitmaps(first.Manifest.ID, "")
	checkTracking(BackupTrackingActive)
	run("/usr/bin/qemu-io", "-f", "qcow2", "-c", "write -P 23 2M 64k", systemDisk)
	incremental := create(NewID(), backup.IncrementalDiskBackup, first.Manifest.ID)
	checkBitmaps(incremental.Manifest.ID, first.Manifest.ID)
	restore(incremental, "incremental-restore")

	run("/usr/bin/qemu-io", "-f", "qcow2", "-c", "write -P 31 10M 64k", systemDisk)
	replayed := create(incremental.Manifest.ID, backup.IncrementalDiskBackup, first.Manifest.ID)
	if replayed.SHA256 != incremental.SHA256 {
		t.Fatal("backup retry replaced the previously captured point")
	}
	run(imageTool, "bitmap", "--disable", "-f", "qcow2", systemDisk, prefix+incremental.Manifest.ID)
	checkTracking(BackupTrackingNeedsFull)
	fallback := create(NewID(), backup.FullDiskBackup, "")
	checkBitmaps(fallback.Manifest.ID, incremental.Manifest.ID)
	checkTracking(BackupTrackingActive)
	restore(fallback, "fallback-restore")
}

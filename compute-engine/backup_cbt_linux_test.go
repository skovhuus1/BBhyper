package compute

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
)

func TestAppendBackupBitmapRanges(t *testing.T) {
	const diskBytes = 2*backupBitmapGranularity + 512
	encode := func(fields ...uint32) []byte {
		var data []byte
		for _, field := range fields {
			data = binary.BigEndian.AppendUint32(data, field)
		}
		return data
	}
	dirty, covered, err := appendBackupBitmapRanges(nil, encode(65536, 0, 65536, 1), 0, diskBytes, diskBytes)
	if err != nil || covered != 131072 {
		t.Fatalf("read initial bitmap ranges: %v %d %v", dirty, covered, err)
	}
	dirty, covered, err = appendBackupBitmapRanges(dirty, encode(512, 1), covered, diskBytes, diskBytes)
	if err != nil || covered != diskBytes || !slices.Equal(dirty, []backup.DiskRange{{Offset: 65536, Length: 66048}}) {
		t.Fatalf("append adjacent bitmap range: %v %d %v", dirty, covered, err)
	}
	for _, invalid := range [][]byte{
		{}, encode(131584), encode(0, 0), encode(131584, 2), encode(131585, 0), encode(1, 0, 131583, 1),
	} {
		if _, _, err := appendBackupBitmapRanges(nil, invalid, 0, diskBytes, diskBytes); err == nil {
			t.Errorf("accepted invalid bitmap extents: %x", invalid)
		}
	}
	_, covered, err = appendBackupBitmapRanges(nil, encode(diskBytes, 0), 0, backupBitmapGranularity, diskBytes)
	if err != nil || covered != diskBytes {
		t.Fatalf("a final extent covering more than the requested window was rejected: %d %v", covered, err)
	}
	if _, _, err := appendBackupBitmapRanges(nil, encode(131072, 0, 512, 1), 0, backupBitmapGranularity, diskBytes); err == nil {
		t.Fatal("accepted an additional extent after the requested window")
	}
}

func TestReadBackupNBDStatus(t *testing.T) {
	const handle, contextID = 19, 7
	order := binary.BigEndian
	header := func(flags, kind uint16, cookie uint64, length uint32) []byte {
		var wire [20]byte
		order.PutUint32(wire[:4], nbdStructuredReplyMagic)
		order.PutUint16(wire[4:6], flags)
		order.PutUint16(wire[6:8], kind)
		order.PutUint64(wire[8:16], cookie)
		order.PutUint32(wire[16:], length)
		return wire[:]
	}
	payload := order.AppendUint32(nil, contextID)
	payload = order.AppendUint32(payload, backupBitmapGranularity)
	payload = order.AppendUint32(payload, 1)
	status := func(flags uint16, cookie uint64) []byte {
		return append(header(flags, nbdBlockStatusReply, cookie, uint32(len(payload))), payload...)
	}
	withSeparateEnd := append(status(0, handle), header(nbdReplyDone, 0, handle, 0)...)
	for _, wire := range [][]byte{status(nbdReplyDone, handle), withSeparateEnd} {
		descriptors, err := readBackupNBDStatus(bytes.NewReader(wire), handle, contextID, 1)
		if err != nil || !bytes.Equal(descriptors, payload[4:]) {
			t.Fatalf("valid QEMU block status was rejected: %x %v", descriptors, err)
		}
	}
	for _, wire := range [][]byte{
		status(nbdReplyDone, handle+1), status(2, handle), status(0, handle),
		append(withSeparateEnd[:len(withSeparateEnd)-20], header(nbdReplyDone, 0x8001, handle, 0)...),
		header(nbdReplyDone, nbdBlockStatusReply, handle, 4+8*(maxBackupBitmapExtents+1)),
	} {
		if _, err := readBackupNBDStatus(bytes.NewReader(wire), handle, contextID, maxBackupBitmapExtents); err == nil {
			t.Errorf("invalid QEMU block status was accepted: %x", wire)
		}
	}
	if _, err := readBackupNBDStatus(bytes.NewReader(status(nbdReplyDone, handle)), handle, contextID+1, 1); err == nil {
		t.Fatal("an unrelated metadata context was accepted")
	}
}

func TestNativeBackupBitmapView(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_DISK_IMPORT") != "1" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux node with QEMU and Bubblewrap")
	}
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "system.qcow2")
	const capacity = 3 << 30
	const secondOffset = 2<<30 + 2<<20
	marker := "bbh-cbt-1111111111111111-" + NewID()
	if output, err := exec.CommandContext(ctx, imageTool, "create", "-f", "qcow2", path, "3G").CombinedOutput(); err != nil {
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
	sandbox := diskToolSandbox{credential: diskOwnerCredential(disk)}
	if _, err := sandbox.image(ctx, []*os.File{file}, "bitmap", "--add", "--enable",
		"-g", "65536", "-f", "qcow2", importSource, marker); err != nil {
		t.Fatalf("create bitmap as VM disk owner: %v", err)
	}
	if output, err := exec.CommandContext(ctx, "/usr/bin/qemu-io", "-f", "qcow2", "-c",
		"write -P 23 2M 64k", "-c", "write -P 42 2050M 64k", path).CombinedOutput(); err != nil {
		t.Fatalf("write changed blocks: %s (%v)", output, err)
	}
	view, err := openBackupDiskView(ctx, disk, marker)
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	dirty, err := view.ranges(marker, capacity)
	wantRanges := []backup.DiskRange{{Offset: 2 << 20, Length: 64 << 10}, {Offset: secondOffset, Length: 64 << 10}}
	if err != nil || !slices.Equal(dirty, wantRanges) {
		t.Fatalf("read on-disk changed blocks: %v, %v", dirty, err)
	}
	if _, err := view.ranges("bbh-cbt-1111111111111111-"+NewID(), capacity); err == nil {
		t.Fatal("accepted an absent bitmap context")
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
		t.Skip("requires root on a disposable Linux node with systemd, QEMU and Bubblewrap")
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

	vm := Definition{Version: DisconnectedDataDisksVersion, ID: NewID(), Name: "Offline CBT fixture", VCPUs: 1,
		MemoryMiB: 384, DiskGiB: 1, DataDiskController: true}
	extra := VMDataDisk{ID: NewID(), Slot: 1, SizeGiB: 1, Disconnected: true}
	vm.DataDisks[0] = extra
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
	must(provisionVMDataDisk(ctx, private, extra))
	extraPath := filepath.Join(private, extra.fileName())
	run("/usr/bin/qemu-io", "-f", "qcow2", "-c", "write -P 55 18M 64k", extraPath)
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
	checkTracking := func(want, wantData string) {
		t.Helper()
		report, err := readBackupTracking(ctx, vm, definitions, state)
		must(err)
		if !report.Valid(vm.ID) || report.State != want || report.ConfigurationRevision != vm.Revision() ||
			len(report.DataDisks) != 1 || report.DataDisks[0].DiskID != extra.ID || report.DataDisks[0].State != wantData ||
			(report.DataDisks[0].ResetRevision != "") != (wantData == BackupTrackingActive || wantData == BackupTrackingNeedsFull) {
			t.Fatalf("tracking state is %+v, want %s for the system disk and %s for the data disk", report, want, wantData)
		}
	}
	checkDataMode := func(point backup.RecoveryPoint, mode, base string) {
		t.Helper()
		extraEntry, found := point.Manifest.ChunkedDataDisks[extra.ID]
		if !found || point.Manifest.Version != backup.MultiDiskVersion || extraEntry.Mode != mode ||
			extraEntry.BasePointID != base || extraEntry.SourceIdentity == "" || extraEntry.VirtualBytes != extra.SizeGiB<<30 {
			t.Fatalf("unexpected data disk checkpoint: %+v", extraEntry)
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

	stale := vm
	stale.Name += " previous"
	if _, err := readBackupTracking(ctx, stale, definitions, state); !errors.Is(err, ErrBackupTrackingChanged) {
		t.Fatalf("unexpected report for a stale definition: %v", err)
	}
	checkTracking(BackupTrackingUnconfigured, BackupTrackingUnconfigured)
	first := create(NewID(), backup.FullDiskBackup, "")
	checkDataMode(first, backup.FullDiskBackup, "")
	checkBitmaps(first.Manifest.ID, "")
	checkTracking(BackupTrackingActive, BackupTrackingActive)
	run("/usr/bin/qemu-io", "-f", "qcow2", "-c", "write -P 23 2M 64k", systemDisk)
	run("/usr/bin/qemu-io", "-f", "qcow2", "-c", "write -P 66 40M 64k", extraPath)
	incremental := create(NewID(), backup.IncrementalDiskBackup, first.Manifest.ID)
	checkDataMode(incremental, backup.IncrementalDiskBackup, first.Manifest.ID)
	checkBitmaps(incremental.Manifest.ID, first.Manifest.ID)
	restore(incremental, "incremental-restore")
	point, err := repository.OpenPoint(incremental.Manifest.ID)
	must(err)
	extraRestore := filepath.Join(state, "extra-restore.qcow2")
	_, err = RestoreBackupDisk(ctx, point, extra.ID, extraRestore)
	must(err)
	restored, err := restoreLocalVMBackup(ctx, point, BackupRestoreOptions{VMID: NewID()}, definitions, state, t.TempDir())
	must(err)
	point.Close()
	run(imageTool, "compare", "-f", "qcow2", "-F", "qcow2", extraPath, extraRestore)
	restoredData := filepath.Join(state, "private", "bbhyper-guest-"+restored.ID, restored.DataDisks[0].fileName())
	run(imageTool, "compare", "-f", "qcow2", "-F", "qcow2", extraPath, restoredData)

	run("/usr/bin/qemu-io", "-f", "qcow2", "-c", "write -P 31 10M 64k", systemDisk)
	replayed := create(incremental.Manifest.ID, backup.IncrementalDiskBackup, first.Manifest.ID)
	if replayed.SHA256 != incremental.SHA256 {
		t.Fatal("backup retry replaced the previously captured point")
	}
	run(imageTool, "bitmap", "--disable", "-f", "qcow2", systemDisk, prefix+incremental.Manifest.ID)
	checkTracking(BackupTrackingNeedsFull, BackupTrackingActive)
	fallback := create(NewID(), backup.FullDiskBackup, "")
	checkDataMode(fallback, backup.IncrementalDiskBackup, incremental.Manifest.ID)
	checkBitmaps(fallback.Manifest.ID, incremental.Manifest.ID)
	checkTracking(BackupTrackingActive, BackupTrackingActive)
	restore(fallback, "fallback-restore")

	run(imageTool, "bitmap", "--add", "--enable", "-f", "qcow2", extraPath, "unrelated-data-bitmap")
	tracking, err := readBackupTracking(ctx, vm, definitions, state)
	must(err)
	dataReset := BackupTrackingReset{DiskID: extra.ID, Revision: tracking.DataDisks[0].ResetRevision, Confirmed: true}
	for _, invalid := range []BackupTrackingReset{
		{DiskID: extra.ID, Revision: tracking.ResetRevision, Confirmed: true},
		{Revision: dataReset.Revision, Confirmed: true},
	} {
		if _, err := resetBackupTracking(ctx, vm.ID, definitions, state, invalid); !errors.Is(err, ErrBackupTrackingChanged) {
			t.Fatalf("another disk's revision was accepted: %v", err)
		}
	}
	for range 2 {
		report, err := resetBackupTracking(ctx, vm.ID, definitions, state, dataReset)
		must(err)
		if !report.ConfirmsReset(vm.ID, extra.ID) || report.State != BackupTrackingActive || report.ResetRevision != tracking.ResetRevision {
			t.Fatalf("offline data reset changed the system status or left a data bitmap: %+v", report)
		}
	}
	dataFile, dataStat, err := openImportDisk(extraPath)
	must(err)
	dataImage, err := inspectBackupQCOW2(ctx, diskConverterInput(dataFile, dataStat))
	must(dataFile.Close())
	must(err)
	if !hasBackupBitmap(dataImage, "unrelated-data-bitmap") {
		t.Fatal("data reset removed an unrelated bitmap")
	}
	dataResetPoint := create(NewID(), backup.IncrementalDiskBackup, fallback.Manifest.ID)
	checkDataMode(dataResetPoint, backup.FullDiskBackup, "")
	if _, err := resetBackupTracking(ctx, vm.ID, definitions, state, dataReset); !errors.Is(err, ErrBackupTrackingChanged) {
		t.Fatalf("a stale data reset could remove a newly created bitmap: %v", err)
	}

	run(imageTool, "bitmap", "--add", "--enable", "-f", "qcow2", systemDisk, "unrelated-bitmap")
	tracking, err = readBackupTracking(ctx, vm, definitions, state)
	must(err)
	reset := BackupTrackingReset{Revision: tracking.ResetRevision, Confirmed: true}
	mustReset := func(request BackupTrackingReset) {
		t.Helper()
		report, err := resetBackupTracking(ctx, vm.ID, definitions, state, request)
		must(err)
		if !report.Valid(vm.ID) || report.State != BackupTrackingUnconfigured ||
			len(report.DataDisks) != 1 || report.DataDisks[0] != (DataDiskBackupTracking{DiskID: extra.ID, State: BackupTrackingUnavailable}) {
			t.Fatalf("reset did not return unconfigured: %+v", report)
		}
	}
	mustReset(reset)
	mustReset(reset)
	checkTracking(BackupTrackingUnconfigured, BackupTrackingActive)
	run("/usr/bin/qemu-io", "-f", "qcow2", "-c", "write -P 42 14M 64k", systemDisk)
	run(imageTool, "bitmap", "--disable", "-f", "qcow2", extraPath, prefix+dataResetPoint.Manifest.ID)
	checkTracking(BackupTrackingUnconfigured, BackupTrackingNeedsFull)
	afterReset := create(NewID(), backup.FullDiskBackup, "")
	checkDataMode(afterReset, backup.FullDiskBackup, "")
	if _, err := resetBackupTracking(ctx, vm.ID, definitions, state, reset); !errors.Is(err, ErrBackupTrackingChanged) {
		t.Fatalf("a retry of an old reset was allowed to remove a new bitmap: %v", err)
	}
	checkBitmaps(afterReset.Manifest.ID, dataResetPoint.Manifest.ID)
	restore(afterReset, "reset-restore")
	previous, err := repository.OpenPoint(incremental.Manifest.ID)
	must(err)
	must(previous.Verify(ctx))
	previous.Close()

	socket := SocketPath(vm.ID)
	must(os.Mkdir(filepath.Dir(socket), 0700))
	t.Cleanup(func() {
		_ = os.Remove(socket)
		_ = os.Remove(filepath.Dir(socket))
	})
	qemu := exec.CommandContext(ctx, "/usr/bin/qemu-system-x86_64", "-machine", "q35,accel=tcg", "-m", "128M",
		"-nodefaults", "-display", "none", "-qmp", "unix:"+socket+",server=on,wait=off",
		"-drive", "if=none,id=sysdisk,file="+systemDisk+",format=qcow2",
		"-device", "virtio-blk-pci,drive=sysdisk,id="+systemDiskDevice)
	var qemuLog bytes.Buffer
	qemu.Stderr = &qemuLog
	must(qemu.Start())
	t.Cleanup(func() {
		_ = qemu.Process.Kill()
		_ = qemu.Wait()
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		power, err := PowerState(ctx, vm.ID)
		if err == nil && power == "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("QEMU did not start: %s (%v)", power, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	tracking, err = readBackupTracking(ctx, vm, definitions, state)
	must(err)
	mustReset(BackupTrackingReset{Revision: tracking.ResetRevision, Confirmed: true})
	checkTracking(BackupTrackingUnconfigured, BackupTrackingActive)
	must(withMonitor(ctx, socket, func(m *qmp) error { return m.call("quit", nil) }))
	if err := qemu.Wait(); err != nil {
		t.Fatalf("could not stop QEMU: %s (%v)", qemuLog.String(), err)
	}
	file, stat, err := openImportDisk(systemDisk)
	must(err)
	defer file.Close()
	image, err := inspectBackupQCOW2(ctx, diskConverterInput(file, stat))
	must(err)
	if len(inspectStoredBackupBitmaps(image).names) != 0 || !hasBackupBitmap(image, "unrelated-bitmap") {
		t.Fatalf("reset touched an unrelated bitmap or left a BBHyper bitmap: %+v", image.FormatSpecific.Data.Bitmaps)
	}
	run(imageTool, "snapshot", "-c", "keep-existing", extraPath)
	checkTracking(BackupTrackingUnconfigured, BackupTrackingFullCopy)
	withSnapshot := create(NewID(), backup.FullDiskBackup, "")
	entry, _, err := withSnapshot.Manifest.DiskFile(extra.ID)
	if err != nil || withSnapshot.Manifest.Version != backup.ChunkedVersion || entry.Name != extra.fileName() {
		t.Fatalf("data disk with internal snapshots was not saved as a full QCOW2 copy: %+v, %v", entry, err)
	}
	t.Log("verified offline data reset, stale and cross-disk rejection, independent full fallback, single and whole-VM restore, and full QCOW2 copy for snapshots")
}

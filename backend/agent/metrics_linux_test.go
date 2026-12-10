package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

func TestNativeMountedDatastoreMetrics(t *testing.T) {
	uuid := os.Getenv("BBHYPER_TEST_DATASTORE_METRICS_UUID")
	if !ValidID(uuid) || os.Geteuid() != 0 {
		t.Skip("requires a disposable BBHyper node and the UUID of its test partition")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	inventory, err := storage.ListLocalDatastores(ctx)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(inventory.Importable, func(candidate storage.LocalDatastoreImport) bool {
		return candidate.UUID == uuid && candidate.Parent != ""
	})
	if index < 0 {
		t.Fatal("the test partition is not importable")
	}
	candidate := inventory.Importable[index]
	name := "metrics-" + compute.NewID()[:8]
	plan := storage.LocalDatastorePlan{Name: name, Disk: candidate.ZFSPoolDiskRef}
	if _, err := storage.ImportLocalDatastore(ctx, compute.NewID(), plan, uuid); err != nil {
		t.Fatal(err)
	}
	read := func() Resource {
		t.Helper()
		view := readStorage("host", "host", readMetricClock(), true)
		index := slices.IndexFunc(view.resources, func(r Resource) bool { return r.ExternalID == uuid })
		if index < 0 || view.incomplete {
			t.Fatalf("the registered storage is absent: %+v", view)
		}
		return view.resources[index]
	}
	before := read()
	choices, err := backup.VMDataStoreChoices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !ValidID(before.StorageVMStoreID) || !slices.ContainsFunc(choices, func(store backup.LocalBackupStorage) bool {
		return store.Name == name && store.ID == before.StorageVMStoreID
	}) {
		t.Fatalf("the registered filesystem did not resolve to the original VM storage choice: %+v", choices)
	}
	if before.Status != "available" || before.StorageFilesystem != "ext4" ||
		before.StorageBacking == nil || before.StorageBacking.Device != candidate.Device ||
		!slices.Contains(before.StorageBacking.Disks, candidate.Parent) ||
		before.TotalDisk == nil || before.StorageFreeBytes == nil || before.DiskBytes == nil ||
		*before.StorageFreeBytes+*before.DiskBytes > *before.TotalDisk || before.Metrics == nil {
		t.Fatalf("unexpected datastore observation: %+v", before)
	}
	run := func(program string, args ...string) {
		t.Helper()
		if output, err := exec.CommandContext(ctx, program, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", program, err, output)
		}
	}
	mount := filepath.Join("/mnt/bbhyper-backup-volumes", name)
	probe := filepath.Join(mount, "metrics-probe")
	run("dd", "if=/dev/zero", "of="+probe, "bs=1M", "count=8", "oflag=direct", "conv=fsync")
	run("dd", "if="+probe, "of=/dev/null", "bs=1M", "count=8", "iflag=direct")
	// Linux exposes the sampling clock with a resolution of 10 ms.
	time.Sleep(20 * time.Millisecond)
	after := read()
	start := before.Metrics.DatastoreIO
	if after.Metrics == nil || after.Metrics.ClockMicros <= before.Metrics.ClockMicros || after.Metrics.Generation != before.Metrics.Generation {
		t.Fatalf("no second sample for the same boot: %+v", after)
	}
	end := after.Metrics.DatastoreIO
	if end.Source != start.Source || end.ReadBytes-start.ReadBytes < 8<<20 || end.WriteBytes-start.WriteBytes < 8<<20 ||
		end.ReadOperations <= start.ReadOperations || end.WriteOperations <= start.WriteOperations || end.QueueMillis == nil {
		t.Fatalf("direct I/O was not attributed to the test partition: before=%+v after=%+v", start, end)
	}
	if err := os.Remove(probe); err != nil {
		t.Fatal(err)
	}
	run("umount", mount)
	missing := read()
	if missing.Status != "unavailable" || missing.TotalDisk != nil || missing.Metrics != nil || missing.StorageVMStoreID != "" {
		t.Fatalf("an unmounted directory was reported as the datastore: %+v", missing)
	}
	run("mount", "-t", "ext4", "/dev/disk/by-uuid/"+uuid, mount)
	remounted := read()
	if remounted.Status != "available" || remounted.Metrics == nil || remounted.Metrics.DatastoreIO.Source == end.Source ||
		remounted.StorageVMStoreID != before.StorageVMStoreID {
		t.Fatalf("the remounted datastore reused the previous baseline: %+v", remounted)
	}
	t.Logf("%s on %s observed %d read bytes and %d written bytes; remount reset the baseline",
		candidate.Device, candidate.Parent, end.ReadBytes-start.ReadBytes, end.WriteBytes-start.WriteBytes)
}

func TestLinuxStorageFailureAndRecovery(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "iso")
	const agent = "1bf58e21-32f7-44b7-9c4c-fda78319449b"
	missing := storageDirectory(agent, "local", directory).resources[0]
	if missing.Status != "unavailable" || missing.TotalDisk != nil || !ValidID(missing.ExternalID) {
		t.Fatalf("unavailable storage was not reported: %+v", missing)
	}
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	recovered := storageDirectory(agent, "local", directory).resources[0]
	if recovered.Status != "available" || recovered.TotalDisk == nil || recovered.DiskBytes == nil || recovered.ExternalID != missing.ExternalID {
		t.Fatalf("recovered storage did not retain its identifier: %+v", recovered)
	}
}

func TestVMHostStorage(t *testing.T) {
	dir := t.TempDir()
	initial := vmHostStorage(dir)
	if initial == nil || !initial.valid() {
		t.Fatalf("no capacity on the fresh state directory: %+v", initial)
	}
	private := filepath.Join(dir, "private")
	if err := os.Symlink(dir, private); err != nil {
		t.Fatal(err)
	}
	if space := vmHostStorage(dir); space != nil {
		t.Fatalf("an unexpected private directory link reported capacity: %+v", space)
	}
	if err := os.Remove(private); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(private, 0700); err != nil {
		t.Fatal(err)
	}
	t.Run("separate_filesystem", func(t *testing.T) {
		if os.Getenv("BBHYPER_TEST_HOST_VM_STORAGE") != "1" || os.Geteuid() != 0 {
			t.Skip("requires a disposable Linux node with mount access")
		}
		if out, err := exec.CommandContext(t.Context(), "mount", "-t", "tmpfs", "-o", "size=8m", "none", private).CombinedOutput(); err != nil {
			t.Fatalf("mount dedicated VM state filesystem: %v: %s", err, out)
		}
		t.Cleanup(func() {
			if out, err := exec.Command("umount", private).CombinedOutput(); err != nil {
				t.Errorf("unmount dedicated VM state filesystem: %v: %s", err, out)
			}
		})
		if err := os.WriteFile(filepath.Join(private, "probe"), make([]byte, 1<<20), 0600); err != nil {
			t.Fatal(err)
		}
		want := VMHostStorage{CapacityBytes: 8 << 20, UsedBytes: 1 << 20, FreeBytes: 7 << 20}
		if space := vmHostStorage(dir); space == nil || *space != want || !space.valid() {
			t.Fatalf("expected the private filesystem's capacity, got %+v", space)
		}
		t.Logf("private VM state reported %d capacity, %d used and %d available bytes", want.CapacityBytes, want.UsedBytes, want.FreeBytes)
	})
}

func TestLinuxMetricCounters(t *testing.T) {
	cpu := readHostCPU("cpu 10 2 3 100 5 1 4 2 7 11\ncpu0 1 2 3 4 5 6 7 8\n")
	if cpu == nil || cpu.Busy != 20 || cpu.Total != 127 || cpu.IOWait == nil || *cpu.IOWait != 5 {
		t.Fatalf("unexpected CPU counters: %+v", cpu)
	}
	cpu = readHostCPU("cpu 10 2 3 100 0 1 4 2")
	if cpu == nil || cpu.IOWait == nil || *cpu.IOWait != 0 {
		t.Fatalf("zero I/O wait must be recorded: %+v", cpu)
	}
	disk := readGroupDisk("8:0 rbytes=1024 wbytes=4096 rios=1 wios=2\n8:16 rbytes=512 wbytes=0 rios=1 wios=0")
	if disk == nil || disk.Input != 1536 || disk.Output != 4096 {
		t.Fatalf("unexpected disk counters: %+v", disk)
	}
	network := parseNetworkDevices("lo: 512 0 0 0 0 0 0 0 512 0 0 0 0 0 0 0\neth0: 128 0 0 0 0 0 0 0 64 0 0 0 0 0 0 0")
	if network == nil || network.Input != 128 || network.Output != 64 {
		t.Fatalf("unexpected network counters: %+v", network)
	}
	want := filepath.Join(cgroupRoot, "lxc.payload.guest")
	if got := containerCgroup("0::/lxc.payload.guest/init.scope", "guest"); got != want {
		t.Fatalf("expected container payload cgroup %q, got %q", want, got)
	}
	if got := containerCgroup("0::/system.slice", "system.slice"); got != "" {
		t.Fatalf("a host cgroup was attributed to the container: %q", got)
	}
}

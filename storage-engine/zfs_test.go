package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestZFSPoolInventory(t *testing.T) {
	list, err := parseZFSPools("Main pool\t18446744073709551615\tONLINE\t5368709120\t1073741824\t4294967296\n" +
		"Failed-Pool\t0\tFAULTED\t-\t-\t-\n")
	if err != nil || len(list.Pools) != 2 || list.State != "available" {
		t.Fatalf("unexpected pool inventory: %#v, %v", list, err)
	}
	online, failed := list.Pools[0], list.Pools[1]
	if online.Name != "Main pool" || online.GUID != "18446744073709551615" || online.Health != "ONLINE" ||
		online.SizeBytes == nil || *online.SizeBytes != 5368709120 ||
		online.AllocatedBytes == nil || *online.AllocatedBytes != 1073741824 ||
		online.FreeBytes == nil || *online.FreeBytes != 4294967296 {
		t.Fatalf("lost exact pool fields: %#v", online)
	}
	if failed.Health != "FAULTED" || failed.GUID != "" || failed.SizeBytes != nil || failed.AllocatedBytes != nil || failed.FreeBytes != nil {
		t.Fatalf("unreported values must stay absent: %#v", failed)
	}
	empty, err := parseZFSPools("")
	if err != nil || empty.State != "available" || len(empty.Pools) != 0 {
		t.Fatalf("a readable host can have no pools: %#v, %v", empty, err)
	}
	for _, invalid := range []string{
		"truncated\t1\tONLINE",
		"tank\t1\tONLINE\t9\t-1\t9",
		"tank\t0001\tONLINE\t9\t0\t9",
		"tank\t1\tONLINE\t9\t0\t9\ntank2\t1\tONLINE\t9\t0\t9",
		"tank\t1\tONLINE\t9\t0\t9\ntank\t2\tONLINE\t9\t0\t9",
	} {
		if _, err := parseZFSPools(invalid); err == nil {
			t.Errorf("accepted malformed pool inventory %q", invalid)
		}
	}
}

func TestNativeZFSPoolInventory(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZFS") != "1" {
		t.Skip("requires OpenZFS on a disposable Linux host")
	}
	run := func(tool string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), tool, args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v: %s", tool, args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	dir := t.TempDir()
	disks := []string{filepath.Join(dir, "first.img"), filepath.Join(dir, "second.img")}
	for _, path := range disks {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Truncate(128 << 20); err != nil {
			_ = file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	name := "bbh-ci-" + strings.ToLower(rand.Text())
	cache := filepath.Join(dir, "zpool.cache")
	t.Cleanup(func() {
		if output, err := exec.Command("zpool", "list", "-H", "-o", "name", name).Output(); err == nil &&
			strings.TrimSpace(string(output)) == name {
			if out, err := exec.Command("zpool", "destroy", name).CombinedOutput(); err != nil {
				t.Errorf("clean up isolated pool: %v: %s", err, out)
			}
		}
	})
	plan := ZFSPoolCreatePlan{Name: name, Layout: "mirror", Disks: []ZFSPoolDiskRef{
		{ID: strings.Repeat("a", 64), Revision: strings.Repeat("1", 64)},
		{ID: strings.Repeat("b", 64), Revision: strings.Repeat("2", 64)},
	}}
	receipt := "f3a57019-6c8c-4c62-a6e3-7dce35caac17:" + plan.Revision()
	created, err := createZFSPool(t.Context(), plan, receipt, cache, disks)
	if err != nil || !created.Matches(plan) {
		t.Fatalf("create a cached mirror using BBHyper's OpenZFS path: %+v, %v", created, err)
	}
	guid := created.PoolGUID
	if unmanaged, exists, err := findZFSPoolCreated(t.Context(), ObserveZFS(t.Context()), plan, "foreign", cache); !exists || !errors.Is(err, ErrZFSPoolNameInUse) || unmanaged.PoolGUID != "" {
		t.Fatalf("an existing pool was accepted for a different receipt: %+v, %v", unmanaged, err)
	}
	saved := filepath.Join(dir, "saved.cache")
	config, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(saved, config, 0o600); err != nil {
		t.Fatal(err)
	}
	run("zpool", "export", name)
	run("zpool", "import", "-c", saved, "-o", "cachefile="+cache, guid)
	reused, exists, err := findZFSPoolCreated(t.Context(), ObserveZFS(t.Context()), plan, receipt, cache)
	if err != nil || !exists || reused != created {
		t.Fatalf("cache import did not preserve the exact pool and receipt: %+v, %v", reused, err)
	}
	find := func(ctx context.Context, health string) {
		t.Helper()
		info := ObserveZFS(ctx)
		for _, pool := range info.Pools {
			if pool.Name != name {
				continue
			}
			if pool.GUID != guid || pool.Health != health || pool.SizeBytes == nil || *pool.SizeBytes == 0 ||
				pool.AllocatedBytes == nil || pool.FreeBytes == nil {
				t.Fatalf("unexpected native pool observation: %#v", pool)
			}
			return
		}
		t.Fatalf("native pool missing from %s inventory", info.State)
	}
	find(t.Context(), "ONLINE")
	run("zpool", "offline", name, disks[0])
	find(t.Context(), "DEGRADED")
	run("zpool", "online", name, disks[0])
	run("zpool", "wait", "-t", "resilver", name)
	find(t.Context(), "ONLINE")

	filesystem, volume := name+"/Data share", name+"/vol"
	snapshot := filesystem + "@before-maintenance"
	mount := filepath.Join(dir, "filesystem")
	run("zfs", "create", "-o", "compression=lz4", "-o", "mountpoint="+mount, filesystem)
	t.Run("pool_performance", func(t *testing.T) {
		probe, err := os.OpenFile(filepath.Join(mount, "performance-probe"), os.O_CREATE|os.O_WRONLY|os.O_SYNC, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer probe.Close()
		data := make([]byte, 128<<10)
		if _, err := rand.Read(data); err != nil {
			t.Fatal(err)
		}
		work, stop := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			for offset := int64(0); work.Err() == nil; offset = (offset + int64(len(data))) % (8 << 20) {
				if _, err := probe.WriteAt(data, offset); err != nil {
					done <- err
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			done <- nil
		}()
		samples, err := ReadZFSPoolPerformance(t.Context(), 2*time.Second)
		stop()
		writeErr := <-done
		sample, exists := samples[guid]
		if err != nil || writeErr != nil || !exists || sample.WriteIOPS == 0 || sample.WriteBytesPS == 0 || sample.WriteLatencyNS == 0 {
			t.Fatalf("the mirror's GUID did not report measured writes: %+v, read %v, write %v", samples, err, writeErr)
		}
		t.Logf("pool %s measured %d writes/s, %d bytes/s, and %d ns average write latency",
			guid, sample.WriteIOPS, sample.WriteBytesPS, sample.WriteLatencyNS)
	})
	run("zfs", "create", "-s", "-V", "16M", "-o", "volmode=none", volume)
	run("zfs", "snapshot", snapshot)
	run("zfs", "set", "quota=64M", name)
	run("zpool", "sync", name)
	fields := strings.Fields(run("zfs", "list", "-Hp", "-o", "available,used", name))
	if len(fields) != 2 {
		t.Fatalf("unexpected root dataset size output: %v", fields)
	}
	available, availableErr := strconv.ParseUint(fields[0], 10, 64)
	used, usedErr := strconv.ParseUint(fields[1], 10, 64)
	if availableErr != nil || usedErr != nil || available == 0 || used == 0 || used+available > 64<<20 {
		t.Fatalf("unexpected capacity under 64 MiB root dataset quota: available %s, used %s", fields[0], fields[1])
	}
	vmStorage := WithVMVolumeCapacity(t.Context(), ObserveZFS(t.Context()))
	i := slices.IndexFunc(vmStorage.Pools, func(pool ZFSPool) bool { return pool.GUID == guid })
	if i < 0 || !vmStorage.Valid() {
		t.Fatalf("missing valid VM capacity for pool %s: %+v", guid, vmStorage)
	}
	space := vmStorage.Pools[i]
	if space.VMVolumeCapacityBytes == nil || *space.VMVolumeCapacityBytes != used+available ||
		space.VMVolumeAvailableBytes == nil || *space.VMVolumeAvailableBytes != available ||
		space.SizeBytes == nil || *space.SizeBytes <= *space.VMVolumeCapacityBytes {
		t.Fatalf("the pool did not report the effective root dataset capacity and separate raw capacity: %+v", space)
	}
	t.Logf("pool %s VM capacity is %d bytes with %d available, compared with %d raw bytes",
		guid, *space.VMVolumeCapacityBytes, *space.VMVolumeAvailableBytes, *space.SizeBytes)
	run("zfs", "set", "quota=none", name)
	list, err := ReadZFSDatasets(t.Context(), guid)
	if err != nil || list.Pool != name || !list.Valid(guid) {
		t.Fatalf("read native datasets: %#v, %v", list, err)
	}
	byName := make(map[string]ZFSDataset, len(list.Datasets))
	for _, dataset := range list.Datasets {
		byName[dataset.Name] = dataset
	}
	if data := byName[filesystem]; data.Type != "filesystem" || data.Compression != "lz4" || data.AvailableBytes == nil {
		t.Fatalf("unexpected filesystem: %#v", data)
	}
	if data := byName[volume]; data.Type != "volume" || data.VolumeBytes == nil || *data.VolumeBytes != 16<<20 {
		t.Fatalf("unexpected volume: %#v", data)
	}
	if data := byName[snapshot]; data.Type != "snapshot" || data.ReferencedBytes == nil {
		t.Fatalf("unexpected snapshot: %#v", data)
	}
	if _, err := ReadZFSDatasets(t.Context(), "not-a-guid"); !errors.Is(err, ErrZFSPoolNotFound) {
		t.Fatalf("unknown pool returned %v", err)
	}

	if !slices.Contains(list.CompressionOptions, "zstd") {
		t.Fatalf("Zstandard is not advertised on the test pool: %v", list.CompressionOptions)
	}
	const compressionID = "9c12b3cc-5453-429b-9856-ef861aedc9ba"
	const snapshotID = "3eb3e80c-6714-4525-8951-b20738e7448d"
	change := ZFSChange{PoolGUID: guid, DatasetGUID: byName[filesystem].GUID, Dataset: filesystem,
		Action: "compression", PreviousCompression: "lz4", Compression: "zstd"}
	wrong := change
	wrong.DatasetGUID = byName[volume].GUID
	if _, err := ApplyZFSChange(t.Context(), compressionID, wrong); !errors.Is(err, ErrZFSDatasetChanged) {
		t.Fatalf("operation against another dataset identity: %v", err)
	}
	stale := change
	stale.PreviousCompression = "off"
	if _, err := ApplyZFSChange(t.Context(), compressionID, stale); !errors.Is(err, ErrZFSDatasetChanged) {
		t.Fatalf("stale compression value: %v", err)
	}
	for range 2 {
		result, err := ApplyZFSChange(t.Context(), compressionID, change)
		if err != nil || !result.Matches(change) {
			t.Fatalf("apply/replay compression: %+v, %v", result, err)
		}
	}
	payload := bytes.Repeat([]byte("bbhyper-compression-fixture\n"), 100000)
	if err := os.WriteFile(filepath.Join(mount, "original.txt"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	run("zpool", "sync", name)
	ratio, err := strconv.ParseFloat(strings.TrimSuffix(run("zfs", "get", "-H", "-o", "value", "compressratio", filesystem), "x"), 64)
	if err != nil || ratio <= 1 {
		t.Fatalf("new test data is not effectively compressed: %f, %v", ratio, err)
	}
	capture := ZFSChange{PoolGUID: guid, DatasetGUID: change.DatasetGUID, Dataset: filesystem,
		Action: "snapshot", Snapshot: "before-maintenance"}
	if _, err := ApplyZFSChange(t.Context(), snapshotID, capture); !errors.Is(err, ErrZFSSnapshotExists) {
		t.Fatalf("existing external snapshot was not preserved: %v", err)
	}
	capture.Snapshot = "bbhyper-test"
	first, err := ApplyZFSChange(t.Context(), snapshotID, capture)
	if err != nil || !first.Matches(capture) {
		t.Fatalf("create snapshot: %+v, %v", first, err)
	}
	replayed, err := ApplyZFSChange(t.Context(), snapshotID, capture)
	if err != nil || replayed != first {
		t.Fatalf("replayed snapshot identity changed: %+v, %v", replayed, err)
	}
	if err := os.WriteFile(filepath.Join(mount, "original.txt"), []byte("changed live data"), 0600); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(filepath.Join(mount, ".zfs", "snapshot", capture.Snapshot, "original.txt"))
	if err != nil || !bytes.Equal(original, payload) {
		t.Fatalf("could not read original data from snapshot: %v", err)
	}
	t.Run("managed VM volume", func(t *testing.T) {
		testNativeVMVolume(t, run, name, guid)
	})
	t.Run("VM volume replacement", func(t *testing.T) {
		testNativeVMVolumeReplacement(t, run, name, guid)
	})
}

func TestZFSDatasetsStayInsideSelectedPool(t *testing.T) {
	pool := ZFSPool{Name: "source", GUID: "99"}
	rows := "source\t1\tfilesystem\tlz4\t8\t16\t8\t-\n" +
		"source/sub@backup\t2\tsnapshot\t-\t0\t-\t4\t-\n"
	result, err := parseZFSDatasets(rows, pool)
	if err != nil || !result.Valid("99") || result.Valid("100") || len(result.Datasets) != 2 ||
		result.Datasets[1].Compression != "" || result.Datasets[1].AvailableBytes != nil {
		t.Fatalf("unexpected dataset inventory: %#v, %v", result, err)
	}
	for _, invalid := range []string{
		"sourceX/sub\t1\tfilesystem\tlz4\t8\t16\t8\t-",
		"source/sub//etc\t1\tfilesystem\tlz4\t8\t16\t8\t-",
		"source/sub@bad/snapshot\t1\tsnapshot\t-\t0\t-\t0\t-",
		"source/sub\t1\tfilesystem\tlz4\t8\t16\t8\t-\nsource/sub\t2\tfilesystem\tlz4\t8\t16\t8\t-",
	} {
		if _, err := parseZFSDatasets(invalid, pool); !errors.Is(err, ErrZFSUnavailable) {
			t.Errorf("accepted invalid dataset response %q: %v", invalid, err)
		}
	}
}

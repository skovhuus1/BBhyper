package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
	run("zpool", "create", "-o", "cachefile=none", "-m", "none", name, "mirror", disks[0], disks[1])
	t.Cleanup(func() {
		if out, err := exec.Command("zpool", "destroy", name).CombinedOutput(); err != nil {
			t.Errorf("clean up isolated pool: %v: %s", err, out)
		}
	})
	guid := run("zpool", "get", "-H", "-o", "value", "guid", name)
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
	run("zfs", "create", "-o", "compression=lz4", filesystem)
	run("zfs", "create", "-s", "-V", "16M", "-o", "volmode=none", volume)
	run("zfs", "snapshot", snapshot)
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

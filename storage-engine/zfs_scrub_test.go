package storage

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestZFSScrubStatus(t *testing.T) {
	pool := ZFSPool{Name: "CI pool", GUID: "12", Health: "ONLINE"}
	header := "pool: CI pool\nstate: ONLINE\n"
	result, err := parseZFSScrubStatus(header+"scan: scrub in progress since Fri Feb  2 09:00:00 2024\n"+
		"  4K repaired, 32.5% done, 1 days 00:01:06 to go\nerrors: No known data errors\n", pool)
	if err != nil || result.State != "running" || result.Progress == nil || *result.Progress != 32.5 ||
		result.ETASeconds == nil || *result.ETASeconds != 86466 || result.DataErrors == nil || *result.DataErrors != 0 ||
		result.StartedAt == nil || result.StartedAt.Hour() != 9 || result.CanStart {
		t.Fatalf("unexpected running scrub: %+v, %v", result, err)
	}
	result, err = parseZFSScrubStatus(header+"scan: scrub repaired 4K in 00:00:03 with 1 errors on Fri Feb  2 09:00:03 2024\n"+
		"errors: 2 data errors, use '-v' for a list\n", pool)
	if err != nil || result.State != "completed" || result.RepairSize != "4K" ||
		result.ScanErrors == nil || *result.ScanErrors != 1 || result.DataErrors == nil || *result.DataErrors != 2 ||
		result.FinishedAt.Sub(*result.StartedAt) != 3*time.Second {
		t.Fatalf("unexpected scrub result: %+v, %v", result, err)
	}
	result, err = parseZFSScrubStatus(header, pool)
	if err != nil || result.State != "idle" || result.DataErrors != nil {
		t.Fatalf("a pool without scan statistics was misrepresented: %+v, %v", result, err)
	}
	result, err = parseZFSScrubStatus(header+"scan: resilver (mirror-0) in progress since Fri Feb  2 09:00:00 2024\n",
		pool)
	if err != nil || result.State != "busy" || result.CanStart {
		t.Fatalf("resilvering pool was not blocked: %+v, %v", result, err)
	}
	if _, err := parseZFSScrubStatus("pool: different\nstate: ONLINE\n", pool); err == nil {
		t.Fatal("scrub status was accepted for a different pool")
	}
}

func TestNativeZFSScrubRepairsAFileBackedMirror(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_ZFS") != "1" {
		t.Skip("requires a disposable host with OpenZFS")
	}
	dir := t.TempDir()
	left, right := filepath.Join(dir, "mirror-a.img"), filepath.Join(dir, "mirror-b.img")
	for _, path := range []string{left, right} {
		mustZFSFile(t, path)
	}
	pool := fmt.Sprintf("bbhscrub%d", os.Getpid())
	mount := filepath.Join(dir, "mount")
	run := func(args ...string) string {
		t.Helper()
		result, err := exec.CommandContext(t.Context(), "zpool", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("zpool %v: %v\n%s", args, err, result)
		}
		return string(result)
	}
	run("create", "-o", "cachefile=none", "-O", "mountpoint="+mount,
		"-O", "compression=off", "-O", "recordsize=4K", pool, "mirror", left, right)
	t.Cleanup(func() {
		if output, err := exec.Command("zpool", "list", "-H", "-o", "name", pool).Output(); err == nil &&
			strings.TrimSpace(string(output)) == pool {
			if output, err := exec.Command("zpool", "destroy", pool).CombinedOutput(); err != nil {
				t.Errorf("destroy disposable pool: %v\n%s", err, output)
			}
		}
	})
	payload := make([]byte, 4096)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(mount, "checksum-fixture")
	if err := os.WriteFile(filename, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	run("export", pool)

	// Change only the located copy in the temporary left member after both copies are exported.
	leftFile, err := os.OpenFile(left, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer leftFile.Close()
	rightFile, err := os.Open(right)
	if err != nil {
		t.Fatal(err)
	}
	defer rightFile.Close()
	leftOffset := zfsFixtureBlock(t, leftFile, payload)
	zfsFixtureBlock(t, rightFile, payload)
	if _, err := leftFile.WriteAt([]byte{payload[0] ^ 0xff}, leftOffset); err != nil {
		t.Fatal(err)
	}
	if err := leftFile.Sync(); err != nil {
		t.Fatal(err)
	}

	run("import", "-d", dir, "-o", "cachefile=none", pool)
	guid := strings.TrimSpace(run("get", "-H", "-o", "value", "guid", pool))
	before, err := ReadZFSScrubStatus(t.Context(), guid)
	if err != nil || before.State != "idle" || !before.CanStart {
		t.Fatalf("cannot scrub the newly imported pool: %+v, %v", before, err)
	}
	if err := StartZFSScrub(t.Context(), guid); err != nil {
		t.Fatal(err)
	}
	run("wait", "-t", "scrub", pool)
	run("sync", pool)
	result, err := ReadZFSScrubStatus(t.Context(), guid)
	if err != nil || result.State != "completed" || result.RepairSize == "0B" || result.RepairSize == "0" ||
		result.ScanErrors == nil || *result.ScanErrors != 0 || result.DataErrors == nil || *result.DataErrors != 0 {
		t.Fatalf("scrub did not report completed repair without permanent data errors: %+v, %v", result, err)
	}
	status := run("status", "-pP", pool)
	var detected bool
	for line := range strings.SplitSeq(status, "\n") {
		device, found := strings.CutPrefix(strings.TrimSpace(line), left)
		if !found {
			continue
		}
		fields := strings.Fields(device)
		if len(fields) == 4 && fields[0] == "ONLINE" {
			count, err := strconv.ParseUint(fields[3], 10, 64)
			detected = err == nil && count > 0
		}
	}
	if !detected {
		t.Fatalf("scrub did not detect a checksum error on the changed member:\n%s", status)
	}
	recovered, err := os.ReadFile(filename)
	if err != nil || !bytes.Equal(recovered, payload) {
		t.Fatalf("filesystem data differed after scrub: %v", err)
	}
	block := make([]byte, len(payload))
	if _, err := leftFile.ReadAt(block, leftOffset); err != nil || !bytes.Equal(block, payload) {
		t.Fatalf("scrub did not repair the bytes on the changed mirror member: %v", err)
	}
}

func mustZFSFile(t *testing.T, path string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := file.Truncate(96 << 20); err != nil {
		t.Fatal(err)
	}
}

func zfsFixtureBlock(t *testing.T, leaf *os.File, data []byte) int64 {
	t.Helper()
	content, err := os.ReadFile(leaf.Name())
	if err != nil {
		t.Fatal(err)
	}
	at := bytes.Index(content, data)
	if at < 0 || bytes.Contains(content[at+len(data):], data) {
		t.Fatalf("expected a unique copy of the test block in %s", leaf.Name())
	}
	return int64(at)
}

package update

import (
	"archive/tar"
	"bytes"
	"crypto/ed25519"
	"os"
	"path"
	"runtime"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestPlanNodeUpdate(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("node release packages currently target amd64")
	}
	system := testNodeRoot(t)
	writeNodeFixture(t, system, "etc/bbhyper/nginx.conf", "edited configuration", 0644)
	writeNodeFixture(t, system, "usr/lib/bbhyper/bbhyper-agent", "agent binary", 0755)
	archive := testNodeArchive(t, validNodeEntries(), nil)
	source, key, _ := signedFixtureWithPackage(t, "1.2.0", "stable", archive)
	plan, err := PlanNodeUpdate(t.Context(), source, system, "stable", []ed25519.PublicKey{key})
	if err != nil {
		t.Fatal(err)
	}
	if plan.InstalledVersion != "1.1.0" || plan.Manifest.Version != "1.2.0" || !ValidID(plan.ID) || !ValidID(plan.PlanID) {
		t.Fatalf("unexpected release plan: %+v", plan)
	}
	want := map[string]string{
		versionPath: "replace", webPath + "/index.html": "add", "etc/bbhyper/nginx.conf": "review-config",
		"usr/lib/bbhyper/bbhyper-agent": "keep",
	}
	info, err := system.Lstat("usr/lib/bbhyper/bbhyper-agent")
	if err != nil {
		t.Fatal(err)
	}
	if uid, gid := nodeOwner(info); uid != 0 || gid != 0 {
		want["usr/lib/bbhyper/bbhyper-agent"] = "replace"
	}
	for _, file := range plan.Files {
		if action, present := want[file.Path]; present {
			if file.Action != action || file.Size <= 0 || !digest.MatchString(file.SHA256) {
				t.Fatalf("unexpected plan entry for %s: %+v", file.Path, file)
			}
			delete(want, file.Path)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing plan entries: %v", want)
	}
	if current, err := system.ReadFile(versionPath); err != nil || string(current) != "BBHyper 1.1.0\n" {
		t.Fatalf("planning changed the installed version: %q, %v", current, err)
	}
	if current, err := system.ReadFile("etc/bbhyper/nginx.conf"); err != nil || string(current) != "edited configuration" {
		t.Fatalf("planning changed installed configuration: %q, %v", current, err)
	}
	if _, err := system.Lstat(webPath); !os.IsNotExist(err) {
		t.Fatalf("planning created the web assets directory: %v", err)
	}
	archive[len(archive)/2] ^= 1
	if err := source.WriteFile(Package, archive, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PlanNodeUpdate(t.Context(), source, system, "stable", []ed25519.PublicKey{key}); err == nil || !strings.Contains(err.Error(), "differs from the signed manifest") {
		t.Fatalf("tampered package was accepted: %v", err)
	}
}

func TestPlanNodeUpdateRejectsIneligiblePayload(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("node release packages currently target amd64")
	}
	for _, test := range []struct {
		name   string
		entry  nodeFixtureEntry
		mutate string
		want   string
	}{
		{name: "incompatible Debian", mutate: "OS", want: "Debian release"},
		{name: "downgrade", mutate: "version", want: "newer"},
		{name: "unexpected system file", entry: nodeFixtureEntry{name: "etc/bbhyper/manager.env", data: "unmanaged", mode: 0644}, want: "unsupported update entry"},
		{name: "unexpected tmpfiles configuration", entry: nodeFixtureEntry{name: "etc/tmpfiles.d/unmanaged.conf", data: "unmanaged", mode: 0644}, want: "unsupported update entry"},
		{name: "duplicate", entry: nodeFixtureEntry{name: webPath + "/index.html", data: "duplicate", mode: 0644}, want: "duplicate update path"},
		{name: "wrong version record", mutate: "package version", want: "version record differs"},
		{name: "symbolic link", entry: nodeFixtureEntry{name: webPath + "/link", link: "index.html", mode: 0644}, want: "unsupported update entry"},
		{name: "appended data", mutate: "padding", want: "nonzero data"},
	} {
		t.Run(test.name, func(t *testing.T) {
			system := testNodeRoot(t)
			entries := validNodeEntries()
			var padding []byte
			switch test.mutate {
			case "OS":
				writeNodeFixture(t, system, "usr/lib/os-release", "ID=debian\nVERSION_CODENAME=bookworm\n", 0644)
			case "version":
				writeNodeFixture(t, system, versionPath, "BBHyper 1.3.0\n", 0644)
			case "package version":
				entries[0].data = "BBHyper 1.3.0\n"
			case "padding":
				padding = []byte("extra archive data")
			}
			if test.entry.name != "" {
				entries = append(entries, test.entry)
			}
			source, key, _ := signedFixtureWithPackage(t, "1.2.0", "stable", testNodeArchive(t, entries, padding))
			_, err := PlanNodeUpdate(t.Context(), source, system, "stable", []ed25519.PublicKey{key})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("want %q error, got %v", test.want, err)
			}
		})
	}
}

func TestPlanNodeUpdateIncludesVMTransferSetup(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("node release packages currently target amd64")
	}
	const tmpfiles = "etc/tmpfiles.d/bbhyper-disk-import.conf"
	const importUnit = "etc/systemd/system/bbhyper-vm-import@.service"
	const exportUnit = "etc/systemd/system/bbhyper-vm-export@.service"
	entries := append(validNodeEntries(),
		nodeFixtureEntry{name: tmpfiles, data: "d /var/lib/bbhyper/content/disk-import 0700 root root -\n", mode: 0644},
		nodeFixtureEntry{name: importUnit, data: "[Service]\nType=oneshot\n", mode: 0644},
		nodeFixtureEntry{name: exportUnit, data: "[Service]\nType=oneshot\nStateDirectory=bbhyper/vm-exports\n", mode: 0644})
	source, key, _ := signedFixtureWithPackage(t, "1.2.0", "stable", testNodeArchive(t, entries, nil))
	plan, err := PlanNodeUpdate(t.Context(), source, testNodeRoot(t), "stable", []ed25519.PublicKey{key})
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, entry := range plan.Files {
		found[entry.Path] = entry.Action
	}
	if found[tmpfiles] != "add" || found[importUnit] != "add" || found[exportUnit] != "add" {
		t.Fatalf("the plan did not include the VM transfer setup: %v", found)
	}
}

type nodeFixtureEntry struct {
	name string
	data string
	mode int64
	link string
}

func validNodeEntries() []nodeFixtureEntry {
	return []nodeFixtureEntry{
		{name: versionPath, data: "BBHyper 1.2.0\n", mode: 0644},
		{name: webPath + "/index.html", data: "web interface", mode: 0644},
		{name: "etc/bbhyper/nginx.conf", data: "distribution config", mode: 0644},
		{name: "usr/lib/bbhyper/bbhyper", data: "manager binary", mode: 0755},
		{name: "usr/lib/bbhyper/bbhyper-agent", data: "agent binary", mode: 0755},
		{name: "usr/lib/bbhyper/bbhyper-compute", data: "compute binary", mode: 0755},
		{name: "usr/lib/bbhyper/bbhyper-release", data: "release binary", mode: 0755},
	}
}

func testNodeArchive(t *testing.T, entries []nodeFixtureEntry, padding []byte) []byte {
	t.Helper()
	var output bytes.Buffer
	compressor, err := zstd.NewWriter(&output, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	archive := tar.NewWriter(compressor)
	dirs := map[string]bool{}
	for _, entry := range entries {
		for dir := path.Dir(entry.name); !dirs[dir]; dir = path.Dir(dir) {
			dirs[dir] = true
			name := "./"
			if dir != "." {
				name += dir + "/"
			}
			if err := archive.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeDir, Mode: 0755}); err != nil {
				t.Fatal(err)
			}
		}
		header := &tar.Header{Name: "./" + entry.name, Typeflag: tar.TypeReg, Mode: entry.mode, Size: int64(len(entry.data))}
		if entry.link != "" {
			header.Typeflag = tar.TypeSymlink
			header.Linkname = entry.link
		}
		if err := archive.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write([]byte(entry.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := compressor.Write(padding); err != nil {
		t.Fatal(err)
	}
	if err := compressor.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func testNodeRoot(t *testing.T) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	writeNodeFixture(t, root, "usr/lib/os-release", "ID=debian\nVERSION_CODENAME=trixie\n", 0644)
	writeNodeFixture(t, root, versionPath, "BBHyper 1.1.0\n", 0644)
	return root
}

func writeNodeFixture(t *testing.T, root *os.Root, name, data string, mode os.FileMode) {
	t.Helper()
	if err := root.MkdirAll(path.Dir(name), 0755); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(name, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

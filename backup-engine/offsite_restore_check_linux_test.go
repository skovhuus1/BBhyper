package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"virtualization-platform/network-engine"
)

func TestNativeSFTPRestoreCheck(t *testing.T) {
	serverPath := os.Getenv("BBHYPER_TEST_SFTP_SERVER")
	guest := os.Getenv("BBHYPER_TEST_SFTP_RESTORE_GUEST")
	binary := os.Getenv("BBHYPER_TEST_BACKUP_COMPUTE")
	if serverPath == "" || guest == "" || binary == "" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable BBHyper KVM node with the remote restore units and guest disk")
	}
	testNativeOffsiteRestoreCheck(t, guest, binary, func(ctx context.Context, work, id, key string) string {
		t.Helper()
		path := filepath.Join(work, "server")
		requireOffsiteTest(t, os.Mkdir(path, 0700))
		host, port, fingerprint, credentials := startSFTPFixture(t, ctx, serverPath, path)
		sshKey := filepath.Join(work, "ssh-key")
		requireOffsiteTest(t, os.WriteFile(sshKey, credentials, 0600))
		profile := sftpRepositoryProfile{ID: id, Name: "Remote check fixture",
			Host: host, Port: port, User: "fixture", HostFingerprint: fingerprint, RemotePath: path, SSHKeyFile: sshKey, IdentityFile: key}
		requireOffsiteTest(t, registerSFTPRepository(ctx, ManagedRepositoriesDir, profile))
		t.Cleanup(func() { _ = os.Remove(filepath.Join(ManagedRepositoriesDir, id+sftpProfileSuffix)) })
		return path
	})
}

func TestNativeNFSRestoreCheck(t *testing.T) {
	testNativeMountedRestoreCheck(t, mountedRepositoryProfile{
		kind: mountedNFS, MountPath: os.Getenv("BBHYPER_TEST_NFS_MOUNT"), Source: os.Getenv("BBHYPER_TEST_NFS_SOURCE"),
		Version: "4.2", Security: "sys",
	})
}

func TestNativeSMBRestoreCheck(t *testing.T) {
	testNativeMountedRestoreCheck(t, mountedRepositoryProfile{
		kind: mountedSMB, MountPath: os.Getenv("BBHYPER_TEST_SMB_MOUNT"), Source: os.Getenv("BBHYPER_TEST_SMB_SOURCE"),
		Version: "3.1.1", Security: "ntlmssp", Subdirectory: "bbhyper",
	})
}

func testNativeMountedRestoreCheck(t *testing.T, profile mountedRepositoryProfile) {
	t.Helper()
	guest, binary := os.Getenv("BBHYPER_TEST_RESTORE_GUEST"), os.Getenv("BBHYPER_TEST_BACKUP_COMPUTE")
	if profile.MountPath == "" || profile.Source == "" || guest == "" || binary == "" || os.Geteuid() != 0 {
		t.Skip("requires a disposable BBHyper KVM node and a dedicated, empty backup test mount")
	}
	path := filepath.Join(profile.MountPath, profile.Subdirectory)
	marker := filepath.Join(path, profile.kind.marker())
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("use a dedicated empty test directory: %v", err)
	}
	testNativeOffsiteRestoreCheck(t, guest, binary, func(ctx context.Context, work, id, key string) string {
		t.Helper()
		profile.ID, profile.Name, profile.IdentityFile = id, "Mounted check fixture", key
		protocol := string(profile.kind)
		config := filepath.Join(work, "mount.json")
		raw, err := json.Marshal(profile)
		requireOffsiteTest(t, err)
		requireOffsiteTest(t, os.WriteFile(config, raw, 0600))
		for _, operation := range []string{"test", "register", "register"} {
			out := runOffsiteTestCommand(t, ctx, binary, "backup", protocol+"-"+operation, "--file", config)
			var result MountedRepositoryTest
			requireOffsiteTest(t, json.Unmarshal(out, &result))
			if result.CapacityBytes == 0 || result.FreeBytes > result.CapacityBytes {
				t.Fatalf("invalid %s capacity for %s: %+v", protocol, operation, result)
			}
		}
		t.Cleanup(func() {
			_ = os.Remove(filepath.Join(ManagedRepositoriesDir, id+profile.kind.suffix()))
			_ = os.Remove(marker)
		})
		if profile.Subdirectory != "" {
			if _, err := os.Stat(filepath.Join(profile.MountPath, profile.kind.marker())); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("registration wrote to the share root: %v", err)
			}
		}
		catalog, err := ReadManagedCatalog(ctx, CatalogQuery{})
		requireOffsiteTest(t, err)
		if !catalog.Valid(CatalogQuery{}) {
			t.Fatalf("registered %s invalidates the catalog: %+v", protocol, catalog)
		}
		for _, item := range catalog.Repositories {
			if item.ID == id && item.Kind == protocol && item.Available {
				return path
			}
		}
		t.Fatalf("mounted %s repository unavailable in catalog: %+v", protocol, catalog)
		return ""
	})
}

func TestNFSMountIdentity(t *testing.T) {
	profile := mountedRepositoryProfile{kind: mountedNFS, MountPath: "/mnt/backup share", Source: "backup:/recovery share", Version: "4.2", Security: "krb5p"}
	mount := `19 30 0:44 / /mnt/backup\040share rw,nosuid,nodev,noexec,relatime shared:2 - nfs4 backup:/recovery\040share rw,vers=4.2,hard,sec=krb5p`
	requireOffsiteTest(t, profile.matchMount(strings.NewReader(mount), 19, false))
	readOnlyMount := strings.Replace(mount, " rw,", " ro,", 1)
	requireOffsiteTest(t, profile.matchMount(strings.NewReader(readOnlyMount), 19, true))
	if err := profile.matchMount(strings.NewReader(readOnlyMount), 19, false); !errors.Is(err, ErrBackupMount) {
		t.Fatalf("accepted a read-only mount for writing: %v", err)
	}
	for _, invalid := range []string{
		strings.Replace(mount, "19 ", "21 ", 1),
		strings.Replace(mount, "backup:/", "other:/", 1),
		strings.Replace(mount, "nosuid,nodev,noexec", "nosuid,nodev", 1),
		strings.Replace(mount, "hard", "soft", 1),
		strings.Replace(mount, "sec=krb5p", "sec=sys", 1),
		strings.Join([]string{mount, mount}, "\n"),
	} {
		if err := profile.matchMount(strings.NewReader(invalid), 19, true); !errors.Is(err, ErrBackupMount) {
			t.Fatalf("accepted a different mount: %s (%v)", invalid, err)
		}
	}
}

func TestSMBMountIdentity(t *testing.T) {
	profile := mountedRepositoryProfile{kind: mountedSMB, MountPath: "/mnt/backup", Source: "//backup/share", Version: "3.1.1",
		Security: "ntlmssp", Subdirectory: "bbhyper"}
	mount := `19 30 0:44 / /mnt/backup rw,nosuid,nodev,noexec,relatime - cifs //backup/share rw,vers=3.1.1,sec=ntlmssp,nodfs,cache=strict,seal`
	requireOffsiteTest(t, profile.matchMount(strings.NewReader(mount), 19, false))
	readOnlyMount := strings.Replace(mount, " rw,", " ro,", 1)
	requireOffsiteTest(t, profile.matchMount(strings.NewReader(readOnlyMount), 19, true))
	if err := profile.matchMount(strings.NewReader(readOnlyMount), 19, false); !errors.Is(err, ErrBackupMount) {
		t.Fatalf("accepted a read-only mount for writing: %v", err)
	}
	unsealed := strings.TrimSuffix(mount, ",seal")
	for _, invalid := range []string{
		unsealed,
		strings.Replace(mount, "//backup/share", "//backup/other", 1),
		strings.Replace(mount, "vers=3.1.1", "vers=2.1", 1),
		strings.Replace(mount, "cache=strict", "cache=loose", 1),
		strings.Replace(mount, ",nodfs", "", 1), mount + ",nostrictsync",
	} {
		if err := profile.matchMount(strings.NewReader(invalid), 19, true); !errors.Is(err, ErrBackupMount) {
			t.Fatalf("accepted a different SMB mount: %s (%v)", invalid, err)
		}
	}
	profile.AllowUnencryptedTransport = true
	requireOffsiteTest(t, profile.matchMount(strings.NewReader(unsealed), 19, false))
	for _, invalid := range []string{"..", "repo/..", "repo/.. ", "repo/../other", "repo\\other", "repo/alternate:stream", "/repo"} {
		if validSMBPath(invalid) {
			t.Fatalf("accepted a non-repository subdirectory: %q", invalid)
		}
	}
}

func requireOffsiteTest(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func runOffsiteTestCommand(t *testing.T, ctx context.Context, executable string, arguments ...string) []byte {
	t.Helper()
	out, err := exec.CommandContext(ctx, executable, arguments...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v: %s", executable, arguments, err, out)
	}
	return out
}

func testNativeOffsiteRestoreCheck(t *testing.T, guest, binary string, register func(ctx context.Context, work, id, key string) string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	run := func(executable string, arguments ...string) []byte {
		t.Helper()
		return runOffsiteTestCommand(t, ctx, executable, arguments...)
	}
	newID := func() string {
		var random [16]byte
		rand.Read(random[:])
		return fmt.Sprintf("%x-%x-%x-%x-%x", random[:4], random[4:6], random[6:8], random[8:10], random[10:])
	}
	work := t.TempDir()
	identity := filepath.Join(work, "identity")
	_, err := GenerateOffsiteRecoveryKey(identity)
	must(err)
	remoteID := newID()
	path := register(ctx, work, remoteID, identity)

	source := ManagedRepository{ID: newID(), Path: filepath.Join(work, "source"), Name: "Original fixture"}
	must(os.Mkdir(source.Path, 0700))
	must(Initialize(source.Path))
	must(RegisterManagedRepository(source))
	t.Cleanup(func() { _ = os.Remove(filepath.Join(ManagedRepositoriesDir, source.ID+".json")) })
	repository, err := OpenRepository(source.Path)
	must(err)
	defer repository.Close()
	pointID, vmID := newID(), newID()
	stage, err := repository.Begin(pointID)
	must(err)
	disk := filepath.Join(source.Path, stage.name, DiskName)
	run("/usr/bin/qemu-img", "convert", "-f", "raw", "-O", "qcow2", guest, disk)
	must(os.Chmod(disk, 0600))
	entry, err := stage.Fingerprint(ctx, DiskName)
	must(err)
	info, err := os.Stat(guest)
	must(err)
	virtualBytes := uint64(info.Size())
	definition := fmt.Sprintf(`{"version":1,"id":%q,"name":"Off-site check fixture","vcpus":1,"memoryMiB":384,"diskGiB":1,
		"importedDisk":{"sourceFormat":"raw","virtualBytes":%d,"request":%q}}`, vmID, virtualBytes, entry.SHA256)
	point, err := stage.Seal(Manifest{Version: Version, ID: pointID, VMID: vmID, CreatedAt: time.Now().UTC(),
		Definition: []byte(definition), VirtualBytes: virtualBytes, Files: []File{entry}})
	must(err)
	must(stage.Publish())
	stage.Close()
	remoteFile := filepath.Join(path, offsiteObjectName(pointID))
	t.Cleanup(func() { _ = os.Remove(remoteFile) })
	copyInput := CopyRequest{VerificationRequest: VerificationRequest{
		RepositoryID: source.ID, PointID: pointID, ManifestSHA256: point.SHA256,
	}, DestinationRepositoryID: remoteID}
	copyID := newID()
	copyJournal := filepath.Join("/etc/bbhyper/vms/.backup-copies", copyID)
	must(os.MkdirAll(copyJournal, 0700))
	t.Cleanup(func() { _ = os.RemoveAll(copyJournal) })
	rawCopy, err := json.Marshal(copyInput)
	must(err)
	must(os.WriteFile(filepath.Join(copyJournal, "request.json"), rawCopy, 0600))
	run("/usr/bin/systemctl", "start", "bbhyper-backup-copy-remote@"+copyID+".service")
	rawCopy, err = os.ReadFile(filepath.Join(copyJournal, "result.json"))
	must(err)
	var copied CopyStatus
	must(json.Unmarshal(rawCopy, &copied))
	if !copied.Valid(copyInput) || copied.State != "completed" || copied.Receipt.Reused {
		t.Fatalf("remote copy did not publish the point: %+v", copied)
	}
	payload, err := os.ReadFile(remoteFile)
	must(err)
	if !bytes.HasPrefix(payload, []byte("age-encryption.org/v1\n")) || bytes.Contains(payload, []byte("Off-site check fixture")) {
		t.Fatal("repository stored readable backup metadata")
	}
	must(os.Rename(source.Path, source.Path+"-offline"))
	verification := VerificationRequest{RepositoryID: remoteID, PointID: pointID, ManifestSHA256: point.SHA256, Offsite: true}
	var verified VerificationReceipt
	must(json.Unmarshal(run(binary, "backup", "verify-offsite", "--repository-id", remoteID,
		"--id", pointID, "--expect-manifest", point.SHA256), &verified))
	if verified.VerificationRequest != verification || verified.Files != 1 {
		t.Fatalf("unexpected off-site CLI receipt: %+v", verified)
	}
	verify := func(id string) VerificationStatus {
		t.Helper()
		dir := filepath.Join("/etc/bbhyper/vms/.backup-verifications", id)
		must(os.MkdirAll(dir, 0700))
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		raw, err := json.Marshal(verification)
		must(err)
		must(os.WriteFile(filepath.Join(dir, "request.json"), raw, 0600))
		run("/usr/bin/systemctl", "start", "bbhyper-backup-verify-offsite@"+id+".service")
		result, err := os.ReadFile(filepath.Join(dir, "result.json"))
		must(err)
		var status VerificationStatus
		must(json.Unmarshal(result, &status))
		if !status.Valid(verification) {
			t.Fatalf("invalid off-site verification receipt: %+v", status)
		}
		return status
	}
	verificationID := newID()
	confirmed := verify(verificationID)
	if confirmed.State != "completed" || confirmed.Receipt.Files != 1 {
		t.Fatalf("off-site systemd verification failed: %+v", confirmed)
	}
	target := ManagedRepository{ID: newID(), Path: filepath.Join(work, "recovery"), Name: "Recovery fixture"}
	must(os.Mkdir(target.Path, 0700))
	must(Initialize(target.Path))
	must(RegisterManagedRepository(target))
	t.Cleanup(func() { _ = os.Remove(filepath.Join(ManagedRepositoriesDir, target.ID+".json")) })
	run(binary, "backup", "copy", "--source-id", remoteID, "--destination-id", target.ID,
		"--id", pointID, "--expect-manifest", point.SHA256)
	recovered, err := OpenRepository(target.Path)
	must(err)
	defer recovered.Close()
	recoveredPoint, err := recovered.OpenPoint(pointID)
	must(err)
	defer recoveredPoint.Close()
	must(recoveredPoint.Verify(ctx))
	if recoveredPoint.SHA256 != point.SHA256 {
		t.Fatal("the remote archive did not preserve the manifest")
	}

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	must(err)
	httpServer := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("unexpected guest access"))
	}), ReadHeaderTimeout: time.Second}
	go func() { _ = httpServer.Serve(listener) }()
	defer httpServer.Close()
	input := RestoreCheckRequest{VerificationRequest: VerificationRequest{
		RepositoryID: remoteID, PointID: pointID, ManifestSHA256: point.SHA256,
	}, RestoreCheckSettings: RestoreCheckSettings{
		TimeoutSeconds: 240, Application: "/bin/check-app",
		Arguments: []string{strconv.Itoa(listener.Addr().(*net.TCPAddr).Port), network.MAC(vmID)},
	}}
	raw, err := json.Marshal(input)
	must(err)
	prepare := func(id string) string {
		t.Helper()
		dir := filepath.Join("/etc/bbhyper/vms/.backup-checks", id)
		must(os.MkdirAll(dir, 0700))
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		must(os.WriteFile(filepath.Join(dir, "request.json"), raw, 0600))
		return filepath.Join(dir, "result.json")
	}
	check := func(id, result string) RestoreCheckStatus {
		t.Helper()
		run("/usr/bin/systemctl", "start", "bbhyper-backup-check-remote@"+id+".service")
		report, err := os.ReadFile(result)
		must(err)
		var status RestoreCheckStatus
		must(json.Unmarshal(report, &status))
		if !status.Valid(id, input) {
			t.Fatalf("invalid restore check receipt: %+v", status)
		}
		for _, path := range []string{"/var/lib/bbhyper/restore-downloads", "/var/lib/bbhyper/restore-work"} {
			if _, err := os.Stat(filepath.Join(path, "run-"+id)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("test left temporary data in %s: %v", path, err)
			}
		}
		return status
	}

	id := newID()
	result := prepare(id)
	pass := check(id, result)
	if pass.State != "completed" || pass.Report.TestVMID == vmID ||
		pass.Report.ApplicationHealthStatus != "passed" || !pass.Report.CleanupCompleted {
		t.Fatalf("off-site recovery did not boot in isolation: %s %+v", pass.ErrorCode, pass.Report)
	}
	payload[len(payload)-1] ^= 1
	must(os.WriteFile(remoteFile, payload, 0600))
	if damaged := verify(newID()); damaged.State != "failed" || damaged.ErrorCode != "backup_catalog_integrity" {
		t.Fatalf("off-site verification accepted a damaged archive: %+v", damaged)
	}
	if replayed := verify(verificationID); replayed.Receipt == nil || *replayed.Receipt != *confirmed.Receipt {
		t.Fatalf("off-site verification replay changed an already confirmed receipt: %+v", replayed)
	}
	bad := newID()
	rejected := check(bad, prepare(bad))
	if rejected.State != "failed" || rejected.ErrorCode != "backup_catalog_integrity" || rejected.Report != nil {
		t.Fatalf("the test accepted a damaged remote copy: %+v", rejected)
	}
	must(os.Remove(result))
	replayed := check(id, result)
	if replayed.Report == nil || *replayed.Report != *pass.Report {
		t.Fatalf("the job did not recover its already confirmed report: %+v", replayed)
	}
}

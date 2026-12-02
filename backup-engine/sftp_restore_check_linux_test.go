package backup

import (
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
		out, err := exec.CommandContext(ctx, executable, arguments...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v: %s", executable, arguments, err, out)
		}
		return out
	}
	newID := func() string {
		var random [16]byte
		rand.Read(random[:])
		return fmt.Sprintf("%x-%x-%x-%x-%x", random[:4], random[4:6], random[6:8], random[8:10], random[10:])
	}
	work := t.TempDir()
	path := filepath.Join(work, "server")
	must(os.Mkdir(path, 0700))
	host, port, fingerprint, credentials := startSFTPFixture(t, ctx, serverPath, path)
	sshKey := filepath.Join(work, "ssh-key")
	must(os.WriteFile(sshKey, credentials, 0600))
	identity := filepath.Join(work, "identity")
	_, err := GenerateSFTPRecoveryKey(identity)
	must(err)
	profile := sftpRepositoryProfile{ID: newID(), Name: "Remote check fixture",
		Host: host, Port: port, User: "fixture", HostFingerprint: fingerprint, RemotePath: path, SSHKeyFile: sshKey, IdentityFile: identity}
	must(registerSFTPRepository(ctx, ManagedRepositoriesDir, profile))
	t.Cleanup(func() { _ = os.Remove(filepath.Join(ManagedRepositoriesDir, profile.ID+sftpProfileSuffix)) })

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
	bytes := uint64(info.Size())
	definition := fmt.Sprintf(`{"version":1,"id":%q,"name":"SFTP check fixture","vcpus":1,"memoryMiB":384,"diskGiB":1,
		"importedDisk":{"sourceFormat":"raw","virtualBytes":%d,"request":%q}}`, vmID, bytes, entry.SHA256)
	point, err := stage.Seal(Manifest{Version: Version, ID: pointID, VMID: vmID, CreatedAt: time.Now().UTC(),
		Definition: []byte(definition), VirtualBytes: bytes, Files: []File{entry}})
	must(err)
	must(stage.Publish())
	stage.Close()
	run(binary, "backup", "copy", "--source-id", source.ID, "--destination-id", profile.ID,
		"--id", pointID, "--expect-manifest", point.SHA256)
	must(os.Rename(source.Path, source.Path+"-offline"))

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	must(err)
	httpServer := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("unexpected guest access"))
	}), ReadHeaderTimeout: time.Second}
	go func() { _ = httpServer.Serve(listener) }()
	defer httpServer.Close()
	input := RestoreCheckRequest{VerificationRequest: VerificationRequest{
		RepositoryID: profile.ID, PointID: pointID, ManifestSHA256: point.SHA256,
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
		t.Fatalf("SFTP recovery did not boot in isolation: %s %+v", pass.ErrorCode, pass.Report)
	}
	remoteFile := filepath.Join(path, offsiteObjectName(pointID))
	payload, err := os.ReadFile(remoteFile)
	must(err)
	payload[len(payload)-1] ^= 1
	must(os.WriteFile(remoteFile, payload, 0600))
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

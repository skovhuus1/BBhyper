package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeSFTPDiskRestore(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_OFFSITE_DISK_RESTORE") != "1" {
		t.Skip("requires a disposable BBHyper installation")
	}
	server := "/usr/lib/openssh/sftp-server"
	if os.Geteuid() != 0 {
		t.Fatal("requires root on a disposable BBHyper installation")
	}
	_, err := os.Stat(server)
	requireOffsiteTest(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	must := func(err error) {
		t.Helper()
		requireOffsiteTest(t, err)
	}
	run := func(executable string, arguments ...string) {
		t.Helper()
		runOffsiteTestCommand(t, ctx, executable, arguments...)
	}
	newID := func() string {
		var random [16]byte
		rand.Read(random[:])
		return fmt.Sprintf("%x-%x-%x-%x-%x", random[:4], random[4:6], random[6:8], random[8:10], random[10:])
	}
	work := t.TempDir()
	remotePath := filepath.Join(work, "server")
	must(os.Mkdir(remotePath, 0700))
	host, port, fingerprint, credentials := startSFTPFixture(t, ctx, server, remotePath)
	key := filepath.Join(work, "sftp-key")
	must(os.WriteFile(key, credentials, 0600))
	identity := filepath.Join(work, "identity")
	_, err = GenerateOffsiteRecoveryKey(identity)
	must(err)
	remoteID := newID()
	must(registerSFTPRepository(ctx, ManagedRepositoriesDir, sftpRepositoryProfile{
		ID: remoteID, Name: "Disk restore fixture", Host: host, Port: port, User: "fixture",
		HostFingerprint: fingerprint, RemotePath: remotePath, SSHKeyFile: key, IdentityFile: identity,
	}))
	t.Cleanup(func() { _ = os.Remove(filepath.Join(ManagedRepositoriesDir, remoteID+sftpProfileSuffix)) })

	source := ManagedRepository{ID: newID(), Path: filepath.Join(work, "source"), Name: "Original disk fixture"}
	must(os.Mkdir(source.Path, 0700))
	must(Initialize(source.Path))
	must(RegisterManagedRepository(source))
	t.Cleanup(func() { _ = os.Remove(filepath.Join(ManagedRepositoriesDir, source.ID+".json")) })
	repository, err := OpenRepository(source.Path)
	must(err)
	defer repository.Close()
	pointID, vmID, dataID := newID(), newID(), newID()
	stage, err := repository.Begin(pointID)
	must(err)
	defer stage.Close()
	makeDisk := func(name string, size int64, contents string) (string, File) {
		t.Helper()
		raw := filepath.Join(work, name+".raw")
		file, err := os.OpenFile(raw, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		must(err)
		_, writeErr := file.WriteString(contents)
		truncateErr := file.Truncate(size)
		must(file.Close())
		must(writeErr)
		must(truncateErr)
		image := filepath.Join(source.Path, stage.name, name)
		run("/usr/bin/qemu-img", "convert", "-f", "raw", "-O", "qcow2", raw, image)
		must(os.Chmod(image, 0600))
		entry, err := stage.Fingerprint(ctx, name)
		must(err)
		return raw, entry
	}
	const systemBytes = 16 << 20
	system, systemEntry := makeDisk(DiskName, systemBytes, "original system disk")
	data, dataEntry := makeDisk(DataDiskName(dataID), 1<<30, "original data disk")
	disk := PointDataDisk{ID: dataID, Slot: 2, SizeGiB: 1}
	meta, err := json.Marshal(map[string]any{"name": "Offsite disk fixture", "dataDisks": []PointDataDisk{disk}})
	must(err)
	point, err := stage.Seal(Manifest{Version: Version, ID: pointID, VMID: vmID, CreatedAt: time.Now().UTC(),
		Definition: meta, VirtualBytes: systemBytes, Files: []File{systemEntry, dataEntry}})
	must(err)
	must(stage.Publish())
	original := VerificationRequest{RepositoryID: source.ID, PointID: pointID, ManifestSHA256: point.SHA256}
	_, err = CopyManagedPoint(ctx, CopyRequest{VerificationRequest: original, DestinationRepositoryID: remoteID})
	must(err)
	archive := filepath.Join(remotePath, offsiteObjectName(pointID))
	ciphertext, err := os.ReadFile(archive)
	must(err)
	if !bytes.HasPrefix(ciphertext, []byte("age-encryption.org/v1\n")) || bytes.Contains(ciphertext, []byte("original data disk")) {
		t.Fatal("the remote repository did not store only encrypted data")
	}
	must(os.Rename(source.Path, source.Path+"-offline"))
	offsite := VerificationRequest{RepositoryID: remoteID, PointID: pointID, ManifestSHA256: point.SHA256, Offsite: true}
	verified, err := VerifyManagedPoint(ctx, offsite)
	must(err)
	if verified.Disks == nil || verified.Disks.SystemBytes != systemBytes ||
		len(verified.Disks.DataDisks) != 1 || verified.Disks.DataDisks[0] != disk {
		t.Fatalf("unexpected verified disk list: %+v", verified.Disks)
	}

	type restoreJob struct {
		id, journal, image string
		input              DiskRestoreRequest
	}
	createJob := func(diskID string) restoreJob {
		t.Helper()
		id := newID()
		job := restoreJob{
			id: id, journal: filepath.Join("/etc/bbhyper/vms/.backup-disk-restores", id),
			image: filepath.Join("/var/lib/bbhyper/content/disk-import", RestoredDiskName(id)),
			input: DiskRestoreRequest{VerificationRequest: offsite, DiskID: diskID},
		}
		must(os.MkdirAll(job.journal, 0700))
		t.Cleanup(func() {
			_ = os.RemoveAll(job.journal)
			_ = os.Remove(job.image)
		})
		raw, err := json.Marshal(job.input)
		must(err)
		must(os.WriteFile(filepath.Join(job.journal, "request.json"), raw, 0600))
		return job
	}
	restore := func(job restoreJob) DiskRestoreStatus {
		t.Helper()
		run("/usr/bin/systemctl", "start", "bbhyper-backup-disk-restore-offsite@"+job.id+".service")
		result, err := os.ReadFile(filepath.Join(job.journal, "result.json"))
		must(err)
		var status DiskRestoreStatus
		must(json.Unmarshal(result, &status))
		if !status.Valid(job.id, job.input) {
			t.Fatalf("invalid disk restore receipt: %+v", status)
		}
		if _, err := os.Stat(filepath.Join("/var/lib/bbhyper/disk-restore-downloads", job.id)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("restore did not clean its decrypted staging directory: %v", err)
		}
		return status
	}
	systemJob, dataJob := createJob(""), createJob(dataID)
	for _, check := range []struct {
		job  restoreJob
		raw  string
		size uint64
	}{
		{systemJob, system, systemBytes},
		{dataJob, data, 1 << 30},
	} {
		status := restore(check.job)
		if status.State != "completed" || status.Receipt.VirtualBytes != check.size {
			t.Fatalf("disk restore did not complete: %+v", status)
		}
		run("/usr/bin/qemu-img", "compare", "-f", "raw", "-F", "qcow2", check.raw, check.job.image)
	}
	if host := os.Getenv("BBHYPER_TEST_OFFSITE_MANAGEMENT_HOST"); host != "" {
		id := newID()
		image := filepath.Join("/var/lib/bbhyper/content/disk-import", RestoredDiskName(id))
		t.Cleanup(func() {
			_ = os.RemoveAll(filepath.Join("/etc/bbhyper/vms/.backup-disk-restores", id))
			_ = os.Remove(image)
		})
		restoreOffsiteDiskThroughHTTPS(t, ctx, host, id, dataJob.input)
		run("/usr/bin/qemu-img", "compare", "-f", "raw", "-F", "qcow2", data, image)
	}

	ciphertext[len(ciphertext)-1] ^= 0xff
	must(os.WriteFile(archive, ciphertext, 0600))
	bad := createJob(dataID)
	if status := restore(bad); status.State != "failed" || status.ErrorCode != "backup_catalog_integrity" {
		t.Fatalf("restore accepted a tampered encrypted archive: %+v", status)
	}
	if _, err := os.Stat(bad.image); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a failed restore published a disk: %v", err)
	}
	must(os.Remove(archive))
	must(os.Remove(filepath.Join(dataJob.journal, "result.json")))
	before, err := os.Stat(dataJob.image)
	must(err)
	if status := restore(dataJob); status.State != "completed" {
		t.Fatalf("completed restore could not be retried after offsite removal: %+v", status)
	}
	after, err := os.Stat(dataJob.image)
	must(err)
	if !os.SameFile(before, after) {
		t.Fatal("retry replaced the published disk")
	}
}

func restoreOffsiteDiskThroughHTTPS(t *testing.T, ctx context.Context, host, id string, input DiskRestoreRequest) {
	t.Helper()
	const origin = "https://127.0.0.1"
	cookie, csrf := os.Getenv("BBHYPER_TEST_OFFSITE_MANAGEMENT_COOKIE"), os.Getenv("BBHYPER_TEST_OFFSITE_MANAGEMENT_CSRF")
	if cookie == "" || csrf == "" {
		t.Fatal("the HTTPS restore fixture requires the disposable administrator session")
	}
	payload, err := json.Marshal(struct {
		ID             string `json:"id"`
		ManifestSHA256 string `json:"manifestSha256"`
		DiskID         string `json:"diskId"`
		Offsite        bool   `json:"offsite"`
	}{id, input.ManifestSHA256, input.DiskID, true})
	requireOffsiteTest(t, err)
	request := func(url string, params ...string) []byte {
		t.Helper()
		args := []string{"--silent", "--show-error", "--fail", "--max-time", "15",
			"--cacert", "/var/lib/bbhyper/credentials/tls.crt", "-b", cookie, url}
		cmd := exec.CommandContext(ctx, "/usr/bin/curl", append(args, params...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("restore through HTTPS: %v: %s", err, out)
		}
		return out
	}
	url := origin + "/api/v1/hosts/" + host + "/backup-repositories/" + input.RepositoryID + "/points/" + input.PointID + "/disk-restores"
	request(url, "-H", "Origin: "+origin, "-H", "X-CSRF-Token: "+csrf, "-H", "Content-Type: application/json", "--data", string(payload))
	deadline := time.Now().Add(time.Minute)
	for {
		var job struct {
			ID        string              `json:"id"`
			Status    string              `json:"status"`
			Result    *DiskRestoreReceipt `json:"result"`
			ErrorCode string              `json:"errorCode"`
		}
		requireOffsiteTest(t, json.Unmarshal(request(origin+"/api/v1/jobs/"+id), &job))
		if job.Status == "completed" {
			if job.ID != id || !(DiskRestoreStatus{State: job.Status, Receipt: job.Result}).Valid(id, input) {
				t.Fatalf("invalid restore receipt from HTTPS: %+v", job.Result)
			}
			return
		}
		if job.Status == "failed" || time.Now().After(deadline) {
			t.Fatalf("HTTPS restore did not complete: %s %s", job.Status, job.ErrorCode)
		}
		time.Sleep(time.Second)
	}
}

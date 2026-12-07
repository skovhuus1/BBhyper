package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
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
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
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
	makeDisk := func(name string, size int64, contents, tree string) (string, File) {
		t.Helper()
		raw := filepath.Join(work, name+".raw")
		file, err := os.OpenFile(raw, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		must(err)
		_, writeErr := file.WriteString(contents)
		truncateErr := file.Truncate(size)
		must(file.Close())
		must(writeErr)
		must(truncateErr)
		if tree != "" {
			run("/usr/sbin/mkfs.ext4", "-F", "-q", "-d", tree, raw)
		}
		image := filepath.Join(source.Path, stage.name, name)
		run("/usr/bin/qemu-img", "convert", "-f", "raw", "-O", "qcow2", raw, image)
		must(os.Chmod(image, 0600))
		entry, err := stage.Fingerprint(ctx, name)
		must(err)
		return raw, entry
	}
	const systemBytes = 16 << 20
	system, systemEntry := makeDisk(DiskName, systemBytes, "original system disk", "")
	proof := []byte{0, 0xff, 0x7f, 0x93}
	tree := filepath.Join(work, "guest-files")
	must(os.Mkdir(tree, 0700))
	must(os.WriteFile(filepath.Join(tree, "bevis.bin"), proof, 0600))
	data, dataEntry := makeDisk(DataDiskName(dataID), 1<<30, "", tree)
	disk := PointDataDisk{ID: dataID, Slot: 2, SizeGiB: 1}
	var dataDisks [MaxDataDisks]PointDataDisk
	dataDisks[disk.Slot-1] = disk
	meta, err := json.Marshal(map[string]any{
		"version": 1, "id": vmID, "name": "Offsite disk fixture", "vcpus": 1, "memoryMiB": 384, "diskGiB": 1,
		"importedDisk":       map[string]any{"request": systemEntry.SHA256, "sourceFormat": "raw", "virtualBytes": systemBytes},
		"dataDiskController": true, "dataDisks": dataDisks,
	})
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
	if !bytes.HasPrefix(ciphertext, []byte("age-encryption.org/v1\n")) || bytes.Contains(ciphertext, []byte("original system disk")) {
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
		request := offsiteFixtureHTTPS(t, ctx)
		restoreOffsiteDiskThroughHTTPS(t, request, host, id, dataJob.input)
		run("/usr/bin/qemu-img", "compare", "-f", "raw", "-F", "qcow2", data, image)
		clone := newID()
		restoredSystem := restoreOffsiteVMThroughHTTPS(t, ctx, request, host, clone, offsite, system, data, systemBytes, disk)
		recoverOffsiteFileThroughHTTPS(t, ctx, request, host, newID(), dataJob.input, archive, proof)
		checkOffsiteVMRestoreReplay(t, ctx, clone, restoredSystem, archive)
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

func offsiteFixtureHTTPS(t *testing.T, ctx context.Context) func(string, ...string) []byte {
	t.Helper()
	const origin = "https://127.0.0.1"
	cookie, csrf := os.Getenv("BBHYPER_TEST_OFFSITE_MANAGEMENT_COOKIE"), os.Getenv("BBHYPER_TEST_OFFSITE_MANAGEMENT_CSRF")
	if cookie == "" || csrf == "" {
		t.Fatal("the HTTPS restore fixture requires the disposable administrator session")
	}
	return func(path string, params ...string) []byte {
		t.Helper()
		args := []string{"--silent", "--show-error", "--fail-with-body", "--max-time", "245",
			"--cacert", "/var/lib/bbhyper/credentials/tls.crt", "-b", cookie,
			"-H", "Origin: " + origin, "-H", "X-CSRF-Token: " + csrf, "-H", "Content-Type: application/json", origin + path}
		cmd := exec.CommandContext(ctx, "/usr/bin/curl", append(args, params...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("restore through HTTPS %s: %v: %s", path, err, out)
		}
		return out
	}
}

func restoreOffsiteDiskThroughHTTPS(t *testing.T, request func(string, ...string) []byte, host, id string, input DiskRestoreRequest) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"id": id, "manifestSha256": input.ManifestSHA256, "diskId": input.DiskID, "offsite": true})
	requireOffsiteTest(t, err)
	point := "/api/v1/hosts/" + host + "/backup-repositories/" + input.RepositoryID + "/points/" + input.PointID
	request(point+"/disk-restores", "--data", string(payload))
	var receipt DiskRestoreReceipt
	requireOffsiteTest(t, json.Unmarshal(awaitOffsiteFixtureJob(t, request, id), &receipt))
	if !(DiskRestoreStatus{State: "completed", Receipt: &receipt}).Valid(id, input) {
		t.Fatalf("invalid restore receipt from HTTPS: %+v", receipt)
	}
}

func restoreOffsiteVMThroughHTTPS(t *testing.T, ctx context.Context, request func(string, ...string) []byte, host, id string,
	source VerificationRequest, system, data string, systemBytes uint64, original PointDataDisk,
) string {
	t.Helper()
	const name = "Recovered offsite guest"
	definition := filepath.Join("/etc/bbhyper/vms", id+".json")
	state := filepath.Join("/var/lib/private", "bbhyper-guest-"+id)
	journal := filepath.Join("/etc/bbhyper/vms/.backup-restores", id)
	t.Cleanup(func() {
		_ = os.Remove(definition)
		_ = os.Remove(filepath.Join("/var/lib", "bbhyper-guest-"+id))
		_ = os.RemoveAll(state)
		_ = os.RemoveAll(journal)
	})
	input := RestoreRequest{VerificationRequest: source, Name: name}
	payload, err := json.Marshal(map[string]any{"id": id, "manifestSha256": source.ManifestSHA256, "offsite": true, "name": name})
	requireOffsiteTest(t, err)
	point := "/api/v1/hosts/" + host + "/backup-repositories/" + source.RepositoryID + "/points/" + source.PointID
	request(point+"/restores", "--data", string(payload))
	var receipt RestoreReceipt
	requireOffsiteTest(t, json.Unmarshal(awaitOffsiteFixtureJob(t, request, id), &receipt))
	if !(RestoreStatus{State: "completed", Receipt: &receipt}).Valid(id, input) ||
		receipt.VMName != name || receipt.VirtualBytes != systemBytes {
		t.Fatalf("invalid complete VM receipt from HTTPS: %+v", receipt)
	}
	saved, err := os.ReadFile(definition)
	requireOffsiteTest(t, err)
	var vm struct {
		ID        string                      `json:"id"`
		Name      string                      `json:"name"`
		DataDisks [MaxDataDisks]PointDataDisk `json:"dataDisks"`
	}
	requireOffsiteTest(t, json.Unmarshal(saved, &vm))
	restoredDisk := vm.DataDisks[original.Slot-1]
	var expectedDisks [MaxDataDisks]PointDataDisk
	expectedDisks[original.Slot-1] = PointDataDisk{ID: restoredDisk.ID, Slot: original.Slot, SizeGiB: original.SizeGiB}
	if vm.ID != id || vm.Name != name || !ValidID(restoredDisk.ID) || restoredDisk.ID == original.ID || vm.DataDisks != expectedDisks {
		t.Fatalf("the restored VM lost its disk identity or topology: %+v", vm)
	}
	restoredSystem := filepath.Join(state, DiskName)
	restoredData := filepath.Join(state, DataDiskName(restoredDisk.ID))
	runOffsiteTestCommand(t, ctx, "/usr/bin/qemu-img", "compare", "-f", "raw", "-F", "qcow2", system, restoredSystem)
	runOffsiteTestCommand(t, ctx, "/usr/bin/qemu-img", "compare", "-f", "raw", "-F", "qcow2", data, restoredData)
	t.Log("the new VM retained both disks from the verified archive")
	return restoredSystem
}

func checkOffsiteVMRestoreReplay(t *testing.T, ctx context.Context, id, disk, archive string) {
	t.Helper()
	staging := filepath.Join("/var/lib/bbhyper/vm-restore-downloads", id)
	if _, err := os.Stat(staging); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the VM restore retained the decrypted archive: %v", err)
	}
	journal := filepath.Join("/etc/bbhyper/vms/.backup-restores", id, "result.json")
	record, err := os.ReadFile(journal)
	requireOffsiteTest(t, err)
	before, err := os.Stat(disk)
	requireOffsiteTest(t, err)
	offline := archive + ".unavailable"
	requireOffsiteTest(t, os.Rename(archive, offline))
	t.Cleanup(func() { _ = os.Rename(offline, archive) })
	requireOffsiteTest(t, os.Remove(journal))
	runOffsiteTestCommand(t, ctx, "/usr/bin/systemctl", "start", "bbhyper-backup-restore-offsite@"+id+".service")
	replayed, err := os.ReadFile(journal)
	requireOffsiteTest(t, err)
	after, err := os.Stat(disk)
	requireOffsiteTest(t, err)
	if !bytes.Equal(record, replayed) || !os.SameFile(before, after) {
		t.Fatal("retry changed the VM or receipt after losing the offsite archive")
	}
	requireOffsiteTest(t, os.Rename(offline, archive))
	t.Log("BBHYPER_INSTALLED_OFFSITE_VM_RESTORE_OK")
}

func awaitOffsiteFixtureJob(t *testing.T, request func(string, ...string) []byte, id string) json.RawMessage {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		var job struct {
			ID        string          `json:"id"`
			Status    string          `json:"status"`
			Result    json.RawMessage `json:"result"`
			ErrorCode string          `json:"errorCode"`
		}
		requireOffsiteTest(t, json.Unmarshal(request("/api/v1/jobs/"+id), &job))
		if job.ID == id && job.Status == "completed" {
			return job.Result
		}
		if job.Status == "failed" || time.Now().After(deadline) {
			t.Fatalf("HTTPS operation %s did not complete: %s %s", id, job.Status, job.ErrorCode)
		}
		time.Sleep(time.Second)
	}
}

func recoverOffsiteFileThroughHTTPS(t *testing.T, ctx context.Context, request func(string, ...string) []byte,
	host, id string, input DiskRestoreRequest, archive string, proof []byte,
) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		requireOffsiteTest(t, err)
	}
	point := "/api/v1/hosts/" + host + "/backup-repositories/" + input.RepositoryID + "/points/" + input.PointID
	payload, err := json.Marshal(map[string]any{"id": id, "manifestSha256": input.ManifestSHA256})
	must(err)
	request(point+"/file-preparations", "--data", string(payload))
	var receipt FilePreparationReceipt
	must(json.Unmarshal(awaitOffsiteFixtureJob(t, request, id), &receipt))
	if !receipt.Valid(id, input.VerificationRequest) || len(receipt.Disks.DataDisks) != 1 || receipt.Disks.DataDisks[0].ID != input.DiskID {
		t.Fatalf("preparation returned the wrong disk layout: %+v", receipt)
	}
	t.Log("verified offsite preparation; disconnecting the archive before reading the guest")
	must(os.Rename(archive, archive+".unavailable"))
	defer func() { must(os.Rename(archive+".unavailable", archive)) }()
	query := func(action, device, path string) string {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"action": action, "device": device, "pathBase64": base64.StdEncoding.EncodeToString([]byte(path)),
			"diskId": input.DiskID, "manifestSha256": input.ManifestSHA256, "offsiteStageId": id})
		must(err)
		return string(raw)
	}
	var volumes struct {
		Filesystems []struct{ Device, Type string }
	}
	must(json.Unmarshal(request(point+"/files", "--data", query("filesystems", "", "")), &volumes))
	if len(volumes.Filesystems) != 1 || volumes.Filesystems[0].Type != "ext4" {
		t.Fatalf("unexpected offsite filesystems: %+v", volumes.Filesystems)
	}
	device := volumes.Filesystems[0].Device
	t.Log("the isolated reader detected the ext4 data disk")
	var directory struct{ Entries []struct{ Name string } }
	must(json.Unmarshal(request(point+"/files", "--data", query("directory", device, "/")), &directory))
	found := false
	for _, entry := range directory.Entries {
		if entry.Name == "bevis.bin" {
			found = true
		}
	}
	if !found {
		t.Fatalf("recovered directory does not contain the test file: %+v", directory)
	}
	var download struct{ ID string }
	must(json.Unmarshal(request(point+"/file-export", "--data", query("entry", device, "/bevis.bin")), &download))
	if !ValidID(download.ID) || !bytes.Equal(request("/api/v1/recovery-files/"+download.ID), proof) {
		t.Fatal("downloaded file differs from the original guest file")
	}
	t.Log("the downloaded file matches the guest bytes")
	cache := filepath.Join("/var/lib/bbhyper/file-recovery-downloads", id)
	receipt.PreparedAt = time.Now().UTC().Add(-time.Hour)
	receipt.ExpiresAt = receipt.PreparedAt.Add(FilePreparationLifetime)
	raw, err := json.Marshal(receipt)
	must(err)
	must(os.WriteFile(filepath.Join(cache, "receipt.json"), raw, 0600))
	code := request(point+"/files", "--data", query("filesystems", "", ""), "--no-fail-with-body", "-o", "/dev/null", "-w", "%{http_code}")
	if string(code) != "410" {
		t.Fatalf("expired file preparation returned HTTP %s", code)
	}
	runOffsiteTestCommand(t, ctx, "/usr/bin/systemctl", "start", "bbhyper-backup-file-expiry.service")
	if _, err := os.Stat(cache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expiry left a decrypted offsite copy: %v", err)
	}
	t.Log("BBHYPER_INSTALLED_OFFSITE_FILE_RECOVERY_OK")
}

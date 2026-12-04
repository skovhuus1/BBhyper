package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func TestOffsiteKeysRejectUnsafeKeyrings(t *testing.T) {
	identity, err := age.GenerateX25519Identity()
	requireOffsiteTest(t, err)
	line := identity.String() + "\n"
	self := offlineRecipientComment + " " + identity.Recipient().String() + "\n"
	for name, data := range map[string]string{
		"same private identity twice": line + line,
		"node used as offline key":    self + line,
		"empty offline recipient":     offlineRecipientComment + "\n" + line,
		"invalid offline recipient":   offlineRecipientComment + " invalid\n" + line,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseOffsiteKeys([]byte(data)); err == nil {
				t.Fatal("accepted an invalid backup keyring")
			}
		})
	}
}

func TestNativeOfflineRecoveryKeyRotation(t *testing.T) {
	sftpServer := os.Getenv("BBHYPER_TEST_SFTP_SERVER")
	binary := os.Getenv("BBHYPER_TEST_BACKUP_COMPUTE")
	if sftpServer == "" || binary == "" || os.Geteuid() != 0 {
		t.Skip("requires root, openssh-sftp-server and the compute binary")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	work := t.TempDir()
	requireOffsiteTest(t, os.Chmod(work, 0700))
	command := func(arguments ...string) ([]byte, error) {
		return exec.CommandContext(ctx, binary, append([]string{"backup"}, arguments...)...).CombinedOutput()
	}
	run := func(arguments ...string) []byte {
		t.Helper()
		output, err := command(arguments...)
		if err != nil {
			t.Fatalf("backup %s: %v\n%s", arguments[0], err, output)
		}
		return output
	}
	keygen := func(name string) (string, string) {
		t.Helper()
		filename := filepath.Join(work, name)
		return filename, strings.TrimSpace(string(run("offsite-keygen", "--file", filename)))
	}
	newRepo := func(name string) string {
		t.Helper()
		path := filepath.Join(work, name)
		requireOffsiteTest(t, os.Mkdir(path, 0700))
		run("init", "--repository", path)
		return path
	}
	setup := func(filename, active, offline string) OffsiteKeyStatus {
		t.Helper()
		args := []string{"offsite-keyring", "--file", filename, "--offline-recipient", offline}
		if active != "" {
			args = append(args, "--active-key", active)
		}
		var status OffsiteKeyStatus
		requireOffsiteTest(t, json.Unmarshal(run(args...), &status))
		return status
	}
	remote := filepath.Join(work, "remote")
	requireOffsiteTest(t, os.Mkdir(remote, 0700))
	host, port, fingerprint, credentials := startSFTPFixture(t, ctx, sftpServer, remote)
	sftpKey := filepath.Join(work, "sftp-login")
	requireOffsiteTest(t, os.WriteFile(sftpKey, credentials, 0600))
	node, nodePublic := keygen("node.age-key")
	oldOffline, oldPublic := keygen("offline-1.age-key")
	newOffline, newPublic := keygen("offline-2.age-key")
	newNode, newNodePublic := keygen("node-2.age-key")
	if status := setup(node, "", oldPublic); status.ActiveRecipient != nodePublic || status.OfflineRecipient != oldPublic {
		t.Fatal("setting the first offline key changed the node identity")
	}
	profile := sftpRepositoryProfile{ID: "3815d35f-2d0c-4aeb-93f9-f1f9f9e3ba86", Name: "Rotation SFTP fixture",
		Host: host, Port: port, User: "fixture", HostFingerprint: fingerprint, RemotePath: remote, SSHKeyFile: sftpKey, IdentityFile: node}
	registry := filepath.Join(work, "registry")
	requireOffsiteTest(t, registerSFTPRepository(ctx, registry, profile))
	source := ManagedRepository{ID: "acfbad7c-c1a7-48ed-81ed-99f55d734573", Name: "Source", Path: newRepo("source")}
	requireOffsiteTest(t, registerManagedRepository(registry, source))
	repository, err := OpenRepository(source.Path)
	requireOffsiteTest(t, err)
	defer repository.Close()
	backupPoint := func(id string) VerificationRequest {
		t.Helper()
		stage, err := repository.Begin(id)
		requireOffsiteTest(t, err)
		defer stage.Close()
		disk := bytes.Repeat([]byte("BBHyper offline key rotation fixture"), 4096)
		requireOffsiteTest(t, stage.Root().WriteFile(DiskName, disk, 0600))
		entry, err := stage.Fingerprint(ctx, DiskName)
		requireOffsiteTest(t, err)
		point, err := stage.Seal(Manifest{Version: Version, ID: id, VMID: source.ID, CreatedAt: time.Now().UTC(),
			VirtualBytes: 512, Definition: []byte(`{"name":"rotation fixture"}`), Files: []File{entry}})
		requireOffsiteTest(t, err)
		requireOffsiteTest(t, stage.Publish())
		input := VerificationRequest{RepositoryID: source.ID, PointID: id, ManifestSHA256: point.SHA256}
		_, err = copyManagedPoint(ctx, registry, CopyRequest{VerificationRequest: input, DestinationRepositoryID: profile.ID})
		requireOffsiteTest(t, err)
		input.RepositoryID, input.Offsite = profile.ID, true
		return input
	}
	oldPoint := backupPoint("22327565-6033-4f99-83f0-f95385252cad")
	if status := setup(node, newNode, newPublic); status.ActiveRecipient != newNodePublic || status.OfflineRecipient != newPublic {
		t.Fatal("key rotation failed to activate the requested keys")
	}
	newPoint := backupPoint("838396bd-c41c-4ba0-83b8-aa875ce5bd51")
	for _, point := range []VerificationRequest{oldPoint, newPoint} {
		_, err := verifyManagedPoint(ctx, registry, point)
		requireOffsiteTest(t, err)
	}
	stat, err := os.Stat(node)
	requireOffsiteTest(t, err)
	if stat.Mode().Perm() != 0600 {
		t.Fatal("key rotation did not retain private file permissions")
	}
	// Remove the fixture's transport configuration and credentials before the CLI recovery.
	requireOffsiteTest(t, os.Remove(filepath.Join(registry, profile.ID+sftpProfileSuffix)))
	requireOffsiteTest(t, os.Remove(sftpKey))
	requireOffsiteTest(t, os.Remove(node))
	recovery := newRepo("independent-recovery")
	for _, version := range []struct {
		point      VerificationRequest
		key, wrong string
	}{{oldPoint, oldOffline, newOffline}, {newPoint, newOffline, oldOffline}} {
		archive := filepath.Join(remote, offsiteObjectName(version.point.PointID))
		args := []string{"offsite-import", "--repository", recovery, "--archive", archive, "--id", version.point.PointID,
			"--expect-manifest", version.point.ManifestSHA256, "--identity"}
		if out, err := command(append(args, version.wrong)...); err == nil || !bytes.Contains(out, []byte("backup integrity check failed")) {
			t.Fatalf("the offline import accepted the wrong generation: %v\n%s", err, out)
		}
		if _, err := os.Stat(filepath.Join(recovery, version.point.PointID)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a failed import left a published point: %v", err)
		}
		var receipt OffsiteImportReceipt
		requireOffsiteTest(t, json.Unmarshal(run(append(args, version.key)...), &receipt))
		if receipt.PointID != version.point.PointID || receipt.ManifestSHA256 != version.point.ManifestSHA256 || receipt.Reused {
			t.Fatalf("unexpected first offline import receipt: %+v", receipt)
		}
		requireOffsiteTest(t, json.Unmarshal(run(append(args, version.key)...), &receipt))
		if !receipt.Reused {
			t.Fatal("the second offline import did not verify and reuse the published point")
		}
		run("verify", "--repository", recovery, "--id", version.point.PointID, "--expect-manifest", version.point.ManifestSHA256)
	}
	t.Log("BBHYPER_NATIVE_OFFLINE_RECOVERY_KEY_ROTATION_OK")
}

package backup

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"filippo.io/age"
)

func TestSMBConnectionRequest(t *testing.T) {
	good := SMBConnectionRequest{RepositoryID: "579e64c6-40b1-443c-82e7-942df1530103", Host: "backup.example.net", Share: "Shared folder",
		Domain: "WORKGROUP", User: "bbh-fixture", Password: "fixture=with,comma", Subdirectory: "remote/backup data", Version: "3.1.1"}
	if !good.Valid() || good.source() != "//backup.example.net/Shared folder" {
		t.Fatal("valid SMB server and share were refused")
	}
	if got := string(smbMountCredentials(good)); got != "username=bbh-fixture\npassword=fixture=with,comma\ndomain=WORKGROUP\n" {
		t.Fatal("SMB credentials were changed during serialization")
	}
	for _, change := range []func(*SMBConnectionRequest){
		func(r *SMBConnectionRequest) { r.Host = "bad,host" },
		func(r *SMBConnectionRequest) { r.Share = "share/other" },
		func(r *SMBConnectionRequest) { r.Subdirectory = "other/../../backups" },
		func(r *SMBConnectionRequest) { r.Subdirectory = "folder." },
		func(r *SMBConnectionRequest) { r.User = "DOMAIN\\username" },
		func(r *SMBConnectionRequest) { r.Password = " leading space" },
		func(r *SMBConnectionRequest) { r.Password = "fixture\ndomain=changed" },
		func(r *SMBConnectionRequest) { r.Version = "3.1.1,noperm" },
	} {
		request := good
		change(&request)
		if request.Valid() {
			t.Error("an invalid SMB mount request was accepted")
		}
	}
}

func TestNativeSMBRepositorySetup(t *testing.T) {
	credentialsSource := os.Getenv("BBHYPER_TEST_SMB_SETUP_CREDENTIALS")
	serverDir := os.Getenv("BBHYPER_TEST_SMB_SETUP_SERVER_DIR")
	if credentialsSource == "" || serverDir == "" {
		t.Skip("requires an isolated writeable Samba SMB3 share on 127.0.0.1")
	}
	password, err := os.ReadFile(credentialsSource)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(password)
	ctx, cancel := context.WithTimeout(t.Context(), 48*time.Second)
	defer cancel()
	var random [16]byte
	rand.Read(random[:])
	id := fmt.Sprintf("%x-%x-%x-%x-%x", random[:4], random[4:6], random[6:8], random[8:10], random[10:])
	input := SMBConnectionRequest{RepositoryID: id, Host: "127.0.0.1", Share: "backup", Subdirectory: "backup data",
		User: "bbhcifsfixture", Password: string(password), Domain: "BBHCI", Version: "3.1.1"}
	mount := managedMountPath(id)
	marker := filepath.Join(serverDir, input.Subdirectory, mountedSMB.marker())
	profile := smbMountProfile(input, mount)
	profile.ManagedMount = true
	identityPath := profile.secretPath("age")
	authPath := profile.secretPath("auth")
	profilePath := filepath.Join(ManagedRepositoriesDir, id+mountedSMB.suffix())
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_ = os.Remove(profilePath)
		_, _ = unmountBackupFixture(cleanup, mount)
		_ = os.Remove(mount)
		_ = os.Remove(identityPath)
		_ = os.Remove(authPath)
		if raw, err := os.ReadFile(marker); err == nil && string(raw) == id+"\n" {
			_ = os.Remove(marker)
		}
	})
	wrong := input
	wrong.Password += "-incorrect"
	if result, err := TestSMBConnection(ctx, wrong); result.Ready || !errors.Is(err, ErrSMBConnection) {
		t.Fatalf("bad SMB credentials unexpectedly passed: result %+v, error %v", result, err)
	}
	preflight, err := TestSMBConnection(ctx, input)
	if err != nil || !preflight.Ready || !preflight.ProbeCleaned || preflight.AvailableBytes == 0 {
		t.Fatalf("SMB preflight failed: result %+v, error %v", preflight, err)
	}
	entries, err := os.ReadDir(filepath.Dir(marker))
	if err != nil || len(entries) != 0 {
		t.Fatalf("preflight left files on the server: %v, error %v", entries, err)
	}
	if _, err := os.Stat(profilePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preflight published a profile: %v", err)
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	register := SMBRegistrationRequest{SMBConnectionRequest: input, Name: "SMB fixture", RecoveryIdentity: identity.String()}
	for range 2 {
		result, err := RegisterSMBRepository(ctx, register)
		if err != nil || !result.Ready {
			t.Fatalf("SMB registration failed: result %+v, error %v", result, err)
		}
	}
	if raw, err := os.ReadFile(marker); err != nil || string(raw) != id+"\n" {
		t.Fatalf("wrong repository identity in share: %q, error %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(serverDir, mountedSMB.marker())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("repository identity escaped the chosen subdirectory: %v", err)
	}
	for _, file := range []string{profilePath, identityPath, authPath} {
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("repository configuration is not private: %s (%v)", file, err)
		}
	}
	assertMount := func() {
		t.Helper()
		wait, done := context.WithTimeout(ctx, 10*time.Second)
		defer done()
		for {
			err := profile.checkCatalogMount()
			if err == nil {
				return
			}
			select {
			case <-wait.Done():
				output, _ := exec.Command("findmnt", "--task", "1", "--mountpoint", mount, "-o", "TARGET,SOURCE,FSTYPE,OPTIONS").CombinedOutput()
				t.Fatalf("registered encrypted SMB share never became available: %v\n%s", err, output)
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	assertMount()
	if result, err := TestSMBConnection(ctx, wrong); result.Ready || !errors.Is(err, ErrSMBConnection) {
		t.Fatalf("bad credentials passed while the correct connection was mounted: result %+v, error %v", result, err)
	}
	checkLink := verifyStorageLink(t, "smb", id)
	if output, err := unmountBackupFixture(ctx, mount); err != nil {
		t.Fatalf("could not unmount the test repository: %v: %s", err, output)
	}
	checkLink(false)
	RefreshManagedBackupMounts(ctx)
	assertMount()
	checkLink(true)
	testMountedPlatformMetadataOnHost(t, id, filepath.Dir(marker))
}

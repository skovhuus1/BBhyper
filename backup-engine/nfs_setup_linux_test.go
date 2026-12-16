package backup

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func TestNFSConnectionRequest(t *testing.T) {
	good := NFSConnectionRequest{RepositoryID: "579e64c6-40b1-443c-82e7-942df1530103", Host: "backup.example.net", Export: "/backup with spaces/BBHyper", Version: "4.2", Security: "krb5p"}
	if !good.Valid() || good.source() != "backup.example.net:/backup with spaces/BBHyper" {
		t.Fatal("valid DNS name and export were refused")
	}
	ipv6 := good
	ipv6.Host = "2001:db8::42"
	if !ipv6.Valid() || ipv6.source() != "[2001:db8::42]:/backup with spaces/BBHyper" {
		t.Fatal("valid IPv6 literal was refused")
	}
	for _, change := range []func(*NFSConnectionRequest){
		func(r *NFSConnectionRequest) { r.Host = "--host=outside" },
		func(r *NFSConnectionRequest) { r.Host = "host:/other" },
		func(r *NFSConnectionRequest) { r.Export = "/backup/../other" },
		func(r *NFSConnectionRequest) { r.Export = "/backup\nother" },
		func(r *NFSConnectionRequest) { r.Version = "4.2,soft" },
		func(r *NFSConnectionRequest) { r.Security = "sys,suid" },
	} {
		request := good
		change(&request)
		if request.Valid() {
			t.Errorf("invalid request accepted: %+v", request)
		}
	}
}

func TestNativeNFSRepositorySetup(t *testing.T) {
	export := os.Getenv("BBHYPER_TEST_NFS_SETUP_EXPORT")
	serverDir := os.Getenv("BBHYPER_TEST_NFS_SETUP_SERVER_DIR")
	if export == "" || serverDir == "" {
		t.Skip("requires an isolated writable NFSv4.2 export on 127.0.0.1")
	}
	testCtx := t.Context()
	ctx, cancel := context.WithTimeout(testCtx, 48*time.Second)
	defer cancel()
	newID := func() string {
		var value [16]byte
		rand.Read(value[:])
		return fmt.Sprintf("%x-%x-%x-%x-%x", value[:4], value[4:6], value[6:8], value[8:10], value[10:])
	}
	id := newID()
	input := NFSConnectionRequest{RepositoryID: id, Host: "127.0.0.1", Export: export, Version: "4.2", Security: "sys"}
	mount := managedMountPath(id)
	marker := filepath.Join(serverDir, mountedNFS.marker())
	identityPath := filepath.Join(ManagedRepositoriesDir, "."+id+".nfs-age")
	profilePath := filepath.Join(ManagedRepositoriesDir, id+mountedNFS.suffix())
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_ = os.Remove(profilePath)
		_, _ = unmountBackupFixture(cleanup, mount)
		_ = os.Remove(mount)
		_ = os.Remove(identityPath)
		if raw, err := os.ReadFile(marker); err == nil && string(raw) == id+"\n" {
			_ = os.Remove(marker)
		}
	})

	wrong := input
	wrong.Export = strings.TrimSuffix(export, "/") + "/missing-" + newID()
	if result, err := TestNFSConnection(ctx, wrong); result.Ready || !errors.Is(err, ErrNFSConnection) {
		t.Fatalf("missing export unexpectedly passed: result %+v, error %v", result, err)
	}
	preflight, err := TestNFSConnection(ctx, input)
	if err != nil || !preflight.Ready || !preflight.ProbeCleaned || preflight.AvailableBytes == 0 {
		t.Fatalf("NFS preflight failed: result %+v, error %v", preflight, err)
	}
	entries, err := os.ReadDir(serverDir)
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
	register := NFSRegistrationRequest{NFSConnectionRequest: input, Name: "NFS fixture", RecoveryIdentity: identity.String()}
	for range 2 {
		result, err := RegisterNFSRepository(ctx, register)
		if err != nil || !result.Ready {
			t.Fatalf("NFS registration failed: result %+v, error %v", result, err)
		}
	}
	if raw, err := os.ReadFile(marker); err != nil || string(raw) != id+"\n" {
		t.Fatalf("wrong repository identity in export: %q, error %v", raw, err)
	}
	for _, file := range []string{profilePath, identityPath} {
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("repository configuration is not private: %s (%v)", file, err)
		}
	}
	other := input
	other.RepositoryID = newID()
	if result, err := TestNFSConnection(ctx, other); result.Ready || !errors.Is(err, ErrManagedRepository) {
		t.Fatalf("another repository ID was accepted: result %+v, error %v", result, err)
	}
	assertMount := func() {
		t.Helper()
		profile := nfsMountProfile(input, mount)
		profile.ManagedMount = true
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
				t.Fatalf("registered NFS export never became available: %v\n%s", err, output)
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	assertMount()
	checkLink := verifyStorageLink(t, "nfs", id)
	if output, err := unmountBackupFixture(ctx, mount); err != nil {
		t.Fatalf("could not unmount the test repository: %v: %s", err, output)
	}
	checkLink(false)
	RefreshManagedBackupMounts(ctx)
	assertMount()
	checkLink(true)
	testMountedPlatformMetadataOnHost(t, id, serverDir)
}

func unmountBackupFixture(ctx context.Context, mount string) ([]byte, error) {
	return exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--collect", "--wait", "--pipe", "--service-type=oneshot",
		"--property=TimeoutStartSec=8s", "--", "/usr/bin/umount", "--", mount).CombinedOutput()
}

func verifyStorageLink(t *testing.T, protocol, id string) func(bool) {
	t.Helper()
	bin := os.Getenv("BBHYPER_TEST_METADATA_COMPUTE")
	if bin == "" {
		return func(bool) {}
	}
	name := "ci-" + id
	call := func(args ...string) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		cmd := []string{"--quiet", "--collect", "--wait", "--pipe", "--service-type=exec", "--property=TimeoutStartSec=10s", "--", bin, "storage-link"}
		raw, err := exec.CommandContext(ctx, "systemd-run", append(cmd, args...)...).CombinedOutput()
		return string(raw), err
	}
	if out, err := call("register", name, protocol, managedMountPath(id)); err != nil || !strings.Contains(out, `"state":"online"`) {
		t.Fatalf("register %s: %v %s", protocol, err, out)
	}
	t.Cleanup(func() { _, _ = call("forget", name) })
	return func(online bool) {
		t.Helper()
		out, err := call("check", name)
		if online != (err == nil) || online && !strings.Contains(out, `"state":"online"`) || !online && !strings.Contains(out, `"state":"unavailable"`) {
			t.Fatalf("storage %s online=%t: %v %s", protocol, online, err, out)
		}
		t.Logf("verified %s link online=%t after mount transition", protocol, online)
	}
}

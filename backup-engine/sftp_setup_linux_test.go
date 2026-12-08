package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeSFTPRepositorySetup(t *testing.T) {
	server := os.Getenv("BBHYPER_TEST_SFTP_SERVER")
	if server == "" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux filesystem with openssh-sftp-server")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	for _, useKey := range []bool{false, true} {
		name := "password"
		if useKey {
			name = "key"
		}
		t.Run(name, func(t *testing.T) {
			testSFTPRepositorySetup(t, ctx, server, useKey)
		})
	}
}

func testSFTPRepositorySetup(t *testing.T, ctx context.Context, server string, useKey bool) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	work := t.TempDir()
	remotePath := filepath.Join(work, "remote")
	must(os.Mkdir(remotePath, 0700))
	host, port, fingerprint, privateKey := startSFTPFixture(t, ctx, server, remotePath)
	probe := SFTPConnectionRequest{Host: host, Port: port, ProbeHostKey: true}
	checkKey, err := TestSFTPConnection(ctx, probe)
	must(err)
	if checkKey.Ready || checkKey.HostFingerprint != fingerprint || checkKey.HostKeyAlgorithm != "ssh-ed25519" {
		t.Fatalf("unexpected SSH key discovered by SFTP: %+v", checkKey)
	}
	rsyncKey, err := TestRsyncConnection(ctx, RsyncConnectionRequest(probe))
	must(err)
	if rsyncKey.Ready || rsyncKey.HostFingerprint != fingerprint {
		t.Fatalf("unexpected SSH key discovered by Rsync: %+v", rsyncKey)
	}
	probe.Password = "fixture-password"
	if _, err := TestSFTPConnection(ctx, probe); !errors.Is(err, ErrSFTPRepository) {
		t.Fatalf("key discovery accepted credentials: %v", err)
	}
	identity := filepath.Join(work, "origin.age")
	_, err = GenerateOffsiteRecoveryKey(identity)
	must(err)
	recovery, err := os.ReadFile(identity)
	must(err)
	input := SFTPRegistrationRequest{SFTPConnectionRequest: SFTPConnectionRequest{
		RepositoryID: "fd2bb802-dfd0-43f9-8ee8-d6aba0552af8", Host: host, Port: port, User: "fixture",
		HostFingerprint: fingerprint, RemotePath: remotePath, BandwidthKiBps: 512,
	}, Name: "SFTP fixture", RecoveryIdentity: string(recovery)}
	if useKey {
		input.PrivateKey = string(privateKey)
	} else {
		input.Password = "fixture-password"
	}
	wrong := input.SFTPConnectionRequest
	wrong.HostFingerprint = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if _, err := TestSFTPConnection(ctx, wrong); !errors.Is(err, ErrSFTPHostKey) {
		t.Fatalf("test connection accepted an unrecognized SSH host: %v", err)
	}
	check, err := TestSFTPConnection(ctx, input.SFTPConnectionRequest)
	must(err)
	if !check.Ready || !check.ProbeCleaned || check.AvailableBytes == nil {
		t.Fatalf("test connection did not verify the SFTP destination: %+v", check)
	}
	if entries, err := os.ReadDir(remotePath); err != nil || len(entries) != 0 {
		t.Fatalf("test connection changed the remote repository: %v, %v", entries, err)
	}
	config := filepath.Join(work, "registry")
	for range 2 {
		result, err := registerSFTPSetup(ctx, config, input)
		must(err)
		if !result.Ready || !result.ProbeCleaned {
			t.Fatalf("registration did not verify write and read: %+v", result)
		}
	}
	root, err := os.OpenRoot(config)
	must(err)
	defer root.Close()
	profile, err := loadSFTPProfile(root, input.RepositoryID)
	must(err)
	if profile.BandwidthKiBps != input.BandwidthKiBps || useKey != (profile.SSHKeyFile != "") {
		t.Fatalf("registration did not preserve the authentication mode or bandwidth")
	}
	auth := profile.PasswordFile
	if useKey {
		auth = profile.SSHKeyFile
	}
	for _, file := range []string{auth, profile.IdentityFile, filepath.Join(config, input.RepositoryID+sftpProfileSuffix)} {
		info, err := os.Stat(file)
		must(err)
		if filepath.Dir(file) != config || info.Mode().Perm() != 0600 {
			t.Fatalf("registration exposed protected material at %s", filepath.Base(file))
		}
	}
	remote, err := connectSFTPRepository(ctx, profile)
	must(err)
	defer remote.close()
	must(remote.checkMarker(false))
	input.RepositoryID = "0c69e3bf-59f9-4be4-a97c-c1695d262f68"
	if _, err := registerSFTPSetup(ctx, config, input); !errors.Is(err, ErrSFTPRepository) {
		t.Fatalf("another repository took over the remote directory: %v", err)
	}
}

package backup

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestNativeManagedSFTPBackup(t *testing.T) {
	serverPath := os.Getenv("BBHYPER_TEST_SFTP_SERVER")
	if serverPath == "" || os.Geteuid() != 0 {
		t.Skip("requires root on a disposable Linux filesystem with openssh-sftp-server")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	work := t.TempDir()
	path := filepath.Join(work, "server")
	must(os.Mkdir(path, 0700))
	host, port, fingerprint, credentials := startSFTPFixture(t, ctx, serverPath, path)
	sshKey := filepath.Join(work, "ssh-key")
	must(os.WriteFile(sshKey, credentials, 0600))
	identity := filepath.Join(work, "recovery.age-key")
	_, err := GenerateOffsiteRecoveryKey(identity)
	must(err)
	_, err = GenerateOffsiteRecoveryKey(identity)
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("the key generator overwrote a recovery identity: %v", err)
	}
	profile := sftpRepositoryProfile{ID: "fd2bb802-dfd0-43f9-8ee8-d6aba0552af8",
		Name: "SFTP fixture", Host: host, Port: port, User: "fixture", HostFingerprint: fingerprint, RemotePath: path,
		SSHKeyFile: sshKey, IdentityFile: identity, BandwidthKiBps: 512}
	wrongHost := profile
	wrongHost.HostFingerprint = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if err := registerSFTPRepository(ctx, filepath.Join(work, "wrong-host"), wrongHost); !errors.Is(err, ErrSFTPHostKey) {
		t.Fatalf("an unexpected server identity was accepted: %v", err)
	}
	sender := filepath.Join(work, "sender")
	receiver := filepath.Join(work, "receiver")
	must(registerSFTPRepository(ctx, sender, profile))
	catalog, err := readManagedCatalog(ctx, sender, CatalogQuery{})
	must(err)
	if !catalog.Valid(CatalogQuery{}) || len(catalog.Repositories) != 1 || catalog.Repositories[0].Kind != "sftp" {
		t.Fatalf("the SFTP destination is missing from the catalog: %+v", catalog)
	}
	makeRepository := func(config, id, leaf string) ManagedRepository {
		t.Helper()
		descriptor := ManagedRepository{ID: id, Path: filepath.Join(work, leaf), Name: leaf}
		must(os.Mkdir(descriptor.Path, 0700))
		must(Initialize(descriptor.Path))
		must(registerManagedRepository(config, descriptor))
		return descriptor
	}
	source := makeRepository(sender, "01725b95-0476-448d-af15-8d81dc87a919", "Source repository")
	target := makeRepository(receiver, "2357ed42-1720-4991-ae95-7c5e0e54bf83", "Recovery repository")
	repository, err := OpenRepository(source.Path)
	must(err)
	defer repository.Close()
	pointID := "174da942-557c-486d-8065-67308e357459"
	stage, err := repository.Begin(pointID)
	must(err)
	defer stage.Close()
	must(stage.Root().Mkdir(TPMDirectory, 0700))
	disk := bytes.Repeat([]byte("private VM backup bytes"), 4096)
	var entries []File
	for _, file := range []struct {
		name string
		data []byte
	}{{DiskName, disk}, {EFIName, []byte("firmware")}, {TPMDirectory + "/state", []byte("private TPM")}} {
		must(stage.Root().WriteFile(file.name, file.data, 0600))
		entry, err := stage.Fingerprint(ctx, file.name)
		must(err)
		entries = append(entries, entry)
	}
	point, err := stage.Seal(Manifest{Version: Version, ID: pointID, VMID: target.ID, CreatedAt: time.Now().UTC(),
		VirtualBytes: 512, Definition: []byte(`{"name":"Private VM manifest"}`), Files: entries})
	must(err)
	must(stage.Publish())
	upload := CopyRequest{VerificationRequest: VerificationRequest{RepositoryID: source.ID, PointID: pointID, ManifestSHA256: point.SHA256},
		DestinationRepositoryID: profile.ID}
	copy, err := copyManagedPoint(ctx, sender, upload)
	must(err)
	if copy.Reused || copy.Files != len(entries) || !copy.ProtectedUntil.IsZero() {
		t.Fatalf("unexpected SFTP receipt: %+v", copy)
	}
	encryptedPath := filepath.Join(path, offsiteObjectName(pointID))
	encrypted, err := os.ReadFile(encryptedPath)
	must(err)
	if !bytes.HasPrefix(encrypted, []byte("age-encryption.org/v1\n")) ||
		bytes.Contains(encrypted, []byte("Private VM manifest")) || bytes.Contains(encrypted, disk[:128]) {
		t.Fatal("the remote object does not contain only encrypted backup data")
	}
	reused, err := copyManagedPoint(ctx, sender, upload)
	must(err)
	if !reused.Reused {
		t.Fatal("replay did not verify and reuse the SFTP archive")
	}
	// The panel registers a populated export on a second node using its existing ID.
	recoveryIdentity, err := os.ReadFile(identity)
	must(err)
	registration := SFTPRegistrationRequest{SFTPConnectionRequest: SFTPConnectionRequest{
		RepositoryID: profile.ID, Host: profile.Host, Port: profile.Port, User: profile.User,
		HostFingerprint: profile.HostFingerprint, RemotePath: profile.RemotePath,
		Password: "fixture-password", BandwidthKiBps: profile.BandwidthKiBps,
	}, Name: "Recovery host SFTP", RecoveryIdentity: string(recoveryIdentity)}
	wrongID := registration
	wrongID.RepositoryID = "9a32826d-7b67-4d12-990a-b8a135b16c5e"
	if _, err := registerSFTPSetup(ctx, receiver, wrongID); !errors.Is(err, ErrSFTPRepository) {
		t.Fatalf("the receiver accepted a different repository identity: %v", err)
	}
	check, err := registerSFTPSetup(ctx, receiver, registration)
	must(err)
	if !check.Ready || !check.ProbeCleaned {
		t.Fatalf("the receiver did not verify the existing export: %+v", check)
	}

	fetch := CopyRequest{VerificationRequest: VerificationRequest{RepositoryID: profile.ID, PointID: pointID, ManifestSHA256: point.SHA256},
		DestinationRepositoryID: target.ID}
	verification := fetch.VerificationRequest
	verification.Offsite = true
	verified, err := verifyManagedPoint(ctx, receiver, verification)
	must(err)
	if verified.VerificationRequest != verification || verified.Files != len(entries) {
		t.Fatalf("unexpected off-site verification receipt: %+v", verified)
	}
	if _, err := os.Stat(filepath.Join(target.Path, pointID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verification materialized a recovery point: %v", err)
	}

	download, err := fetchSFTPPoint(ctx, receiver, fetch)
	must(err)
	if download.Reused || download.StoredBytes != copy.StoredBytes {
		t.Fatalf("unexpected recovery receipt: %+v", download)
	}
	recovered, err := OpenRepository(target.Path)
	must(err)
	defer recovered.Close()
	recoveredPoint, err := recovered.OpenPoint(pointID)
	must(err)
	defer recoveredPoint.Close()
	must(recoveredPoint.Verify(ctx))
	if recoveredPoint.SHA256 != point.SHA256 {
		t.Fatal("the separately registered recovery node restored a different manifest")
	}
	if os.Getenv("BBHYPER_TEST_SFTP_COPY_SERVICE") == "1" {
		checkSFTPHostCommands(t, ctx, work, profile, source, upload)
	}

	failedTarget := makeRepository(receiver, "8072afa9-11ec-4857-b73b-5db132deeee1", "Rejected recovery")
	fetch.DestinationRepositoryID = failedTarget.ID
	wrongIdentityRegistry := filepath.Join(work, "wrong-identity")
	wrongIdentity := profile
	wrongIdentity.IdentityFile = filepath.Join(work, "other.age-key")
	_, err = GenerateOffsiteRecoveryKey(wrongIdentity.IdentityFile)
	must(err)
	must(registerSFTPRepository(ctx, wrongIdentityRegistry, wrongIdentity))
	must(registerManagedRepository(wrongIdentityRegistry, failedTarget))
	if _, err := fetchSFTPPoint(ctx, wrongIdentityRegistry, fetch); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("an unrelated recovery key was accepted: %v", err)
	}
	encrypted[len(encrypted)-1] ^= 1
	must(os.WriteFile(encryptedPath, encrypted, 0600))
	if _, err := verifyManagedPoint(ctx, receiver, verification); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("verification accepted damaged ciphertext: %v", err)
	}
	if _, err := copyManagedPoint(ctx, receiver, fetch); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("altered SFTP archive was accepted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(failedTarget.Path, pointID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an unsuccessful recovery was made visible: %v", err)
	}
}

func checkSFTPHostCommands(t *testing.T, ctx context.Context, work string, profile sftpRepositoryProfile, source ManagedRepository, upload CopyRequest) {
	t.Helper()
	binary := os.Getenv("BBHYPER_TEST_BACKUP_COMPUTE")
	if binary == "" {
		t.Fatal("provide the installed compute binary")
	}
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
	target := ManagedRepository{ID: "b0031cc0-e0be-41bb-9457-d53bff19be04", Name: "CLI recovery", Path: filepath.Join(work, "cli-target")}
	must(os.Mkdir(target.Path, 0700))
	must(Initialize(target.Path))
	for _, repo := range []ManagedRepository{source, target} {
		run(binary, "backup", "register", "--repository", repo.Path, "--id", repo.ID, "--name", repo.Name)
		t.Cleanup(func() { _ = os.Remove(filepath.Join(ManagedRepositoriesDir, repo.ID+".json")) })
	}
	config := filepath.Join(work, "command-profile.json")
	raw, err := json.Marshal(profile)
	must(err)
	must(os.WriteFile(config, raw, 0600))
	run(binary, "backup", "sftp-register", "--file", config)
	t.Cleanup(func() { _ = os.Remove(filepath.Join(ManagedRepositoriesDir, profile.ID+sftpProfileSuffix)) })

	var random [16]byte
	rand.Read(random[:])
	id := fmt.Sprintf("%x-%x-%x-%x-%x", random[:4], random[4:6], random[6:8], random[8:10], random[10:])
	journal := filepath.Join("/etc/bbhyper/vms/.backup-copies", id)
	must(os.MkdirAll(journal, 0700))
	t.Cleanup(func() { _ = os.RemoveAll(journal) })
	raw, err = json.Marshal(upload)
	must(err)
	must(os.WriteFile(filepath.Join(journal, "request.json"), raw, 0600))
	run("/usr/bin/systemctl", "start", "bbhyper-backup-copy-remote@"+id+".service")
	raw, err = os.ReadFile(filepath.Join(journal, "result.json"))
	must(err)
	var status CopyStatus
	must(json.Unmarshal(raw, &status))
	if !status.Valid(upload) || status.State != "completed" || !status.Receipt.Reused {
		t.Fatalf("the installed backup copy service did not verify the SFTP copy: %+v", status)
	}
	raw = run(binary, "backup", "sftp-fetch", "--source-id", profile.ID, "--destination-id", target.ID,
		"--id", upload.PointID, "--expect-manifest", upload.ManifestSHA256)
	var receipt CopyReceipt
	must(json.Unmarshal(raw, &receipt))
	if receipt.Reused || receipt.ManifestSHA256 != upload.ManifestSHA256 {
		t.Fatalf("the recovery CLI did not retrieve the point: %+v", receipt)
	}

	verification := VerificationRequest{RepositoryID: profile.ID, PointID: upload.PointID, ManifestSHA256: upload.ManifestSHA256, Offsite: true}
	var verified VerificationReceipt
	raw = run(binary, "backup", "verify-offsite", "--repository-id", profile.ID, "--id", upload.PointID, "--expect-manifest", upload.ManifestSHA256)
	must(json.Unmarshal(raw, &verified))
	if verified.VerificationRequest != verification || verified.Files != receipt.Files {
		t.Fatalf("the verification CLI did not confirm the remote data: %+v", verified)
	}
	verifyJournal := filepath.Join("/etc/bbhyper/vms/.backup-verifications", id)
	must(os.MkdirAll(verifyJournal, 0700))
	t.Cleanup(func() { _ = os.RemoveAll(verifyJournal) })
	raw, err = json.Marshal(verification)
	must(err)
	must(os.WriteFile(filepath.Join(verifyJournal, "request.json"), raw, 0600))
	run("/usr/bin/systemctl", "start", "bbhyper-backup-verify-offsite@"+id+".service")
	raw, err = os.ReadFile(filepath.Join(verifyJournal, "result.json"))
	must(err)
	var verifiedStatus VerificationStatus
	must(json.Unmarshal(raw, &verifiedStatus))
	if !verifiedStatus.Valid(verification) || verifiedStatus.State != "completed" || verifiedStatus.Receipt.Files != receipt.Files {
		t.Fatalf("the off-site verification service did not confirm the remote data: %+v", verifiedStatus)
	}
}

func startSFTPFixture(t *testing.T, ctx context.Context, binary, root string) (string, uint16, string, []byte) {
	t.Helper()
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, clientKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	host, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	client, err := ssh.NewSignerFromKey(clientKey)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := ssh.MarshalPrivateKey(clientKey, "")
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{
		PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if conn.User() == "fixture" && bytes.Equal(key.Marshal(), client.PublicKey().Marshal()) {
				return nil, nil
			}
			return nil, errors.New("fixture key denied")
		},
		PasswordCallback: func(conn ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if conn.User() == "fixture" && string(password) == "fixture-password" {
				return nil, nil
			}
			return nil, errors.New("fixture login denied")
		},
	}
	config.AddHostKey(host)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			socket, err := listener.Accept()
			if err != nil {
				return
			}
			go serveSFTPFixture(ctx, socket, config, binary, root)
		}
	}()
	address := listener.Addr().(*net.TCPAddr)
	return address.IP.String(), uint16(address.Port), ssh.FingerprintSHA256(host.PublicKey()), pem.EncodeToMemory(secret)
}

func serveSFTPFixture(ctx context.Context, socket net.Conn, config *ssh.ServerConfig, binary, root string) {
	defer socket.Close()
	stop := context.AfterFunc(ctx, func() { _ = socket.Close() })
	defer stop()
	_, channels, requests, err := ssh.NewServerConn(socket, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for open := range channels {
		if open.ChannelType() != "session" {
			_ = open.Reject(ssh.UnknownChannelType, "fixture only provides SFTP")
			continue
		}
		channel, requests, err := open.Accept()
		if err != nil {
			return
		}
		for request := range requests {
			var subsystem struct{ Name string }
			if request.Type != "subsystem" || ssh.Unmarshal(request.Payload, &subsystem) != nil || subsystem.Name != "sftp" {
				_ = request.Reply(false, nil)
				continue
			}
			_ = request.Reply(true, nil)
			cmd := exec.CommandContext(ctx, binary, "-d", root, "-u", "077")
			cmd.Stdin, cmd.Stdout = channel, channel
			_ = cmd.Run()
			break
		}
		_ = channel.Close()
	}
}

package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"virtualization-platform/backup-engine"
)

func TestSSHBackupSetupSeparatesFingerprintAndWriteChecks(t *testing.T) {
	const id = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	const token = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	fingerprint := "SHA256:" + strings.Repeat("A", 43)
	hostKey := backup.SFTPRepositoryCheck{HostFingerprint: fingerprint, HostKeyAlgorithm: "ssh-ed25519"}
	verified := backup.SFTPRepositoryCheck{Ready: true, ProbeCleaned: true}

	testConnection := func(_ context.Context, _ string, request backup.SFTPConnectionRequest) (backup.SFTPRepositoryCheck, error) {
		switch request.Host {
		case "malformed.example":
			return backup.SFTPRepositoryCheck{HostFingerprint: "SHA256:short", HostKeyAlgorithm: "ssh-ed25519"}, nil
		case "wrong-stage.example":
			if request.ProbeHostKey {
				return verified, nil
			}
			return hostKey, nil
		}
		if request.ProbeHostKey {
			return hostKey, nil
		}
		return verified, nil
	}
	handler, err := Handler(token, id, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		TestSFTPConnection: testConnection,
		TestRsyncConnection: func(ctx context.Context, id string, request backup.RsyncConnectionRequest) (backup.RsyncRepositoryCheck, error) {
			return testConnection(ctx, id, backup.SFTPConnectionRequest(request))
		},
		RegisterSFTPRepository: func(_ context.Context, _ string, _ backup.SFTPRegistrationRequest) (backup.SFTPRepositoryCheck, error) {
			return hostKey, nil
		},
		RegisterRsyncRepository: func(_ context.Context, _ string, _ backup.RsyncRegistrationRequest) (backup.RsyncRepositoryCheck, error) {
			return hostKey, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	server, trust, cert := startTestAgent(t, handler)
	client, err := NewClient(server.URL, token, trust, cert)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	for _, protocol := range []struct {
		name     string
		test     func(context.Context, string, backup.SFTPConnectionRequest) (backup.SFTPRepositoryCheck, error)
		register func(context.Context, string, backup.SFTPRegistrationRequest) (backup.SFTPRepositoryCheck, error)
	}{
		{"SFTP", client.TestSFTPConnection, client.RegisterSFTPRepository},
		{"Rsync",
			func(ctx context.Context, id string, input backup.SFTPConnectionRequest) (backup.SFTPRepositoryCheck, error) {
				return client.TestRsyncConnection(ctx, id, backup.RsyncConnectionRequest(input))
			},
			func(ctx context.Context, id string, input backup.SFTPRegistrationRequest) (backup.SFTPRepositoryCheck, error) {
				return client.RegisterRsyncRepository(ctx, id, backup.RsyncRegistrationRequest{
					RsyncConnectionRequest: backup.RsyncConnectionRequest(input.SFTPConnectionRequest),
					Name:                   input.Name,
					RecoveryIdentity:       input.RecoveryIdentity,
				})
			},
		},
	} {
		t.Run(protocol.name, func(t *testing.T) {
			probe := backup.SFTPConnectionRequest{Host: "backup.example", Port: 22, ProbeHostKey: true}
			if check, err := protocol.test(t.Context(), id, probe); err != nil || check != hostKey {
				t.Fatalf("fingerprint probe returned %+v: %v", check, err)
			}
			for _, host := range []string{"malformed.example", "wrong-stage.example"} {
				probe.Host = host
				if _, err := protocol.test(t.Context(), id, probe); !errors.Is(err, ErrProtocol) {
					t.Fatalf("invalid fingerprint reply from %s was accepted: %v", host, err)
				}
			}
			connection := backup.SFTPConnectionRequest{
				RepositoryID: id, Host: "backup.example", Port: 22, User: "backup",
				RemotePath: "/archive", HostFingerprint: fingerprint, Password: "only-a-test",
			}
			if check, err := protocol.test(t.Context(), id, connection); err != nil || check != verified {
				t.Fatalf("write check returned %+v: %v", check, err)
			}
			connection.Host = "wrong-stage.example"
			if _, err := protocol.test(t.Context(), id, connection); !errors.Is(err, ErrProtocol) {
				t.Fatalf("write check accepted a fingerprint-only reply: %v", err)
			}
			registration := backup.SFTPRegistrationRequest{
				SFTPConnectionRequest: connection, Name: "archive", RecoveryIdentity: "test-identity",
			}
			if _, err := protocol.register(t.Context(), id, registration); !errors.Is(err, ErrProtocol) {
				t.Fatalf("registration accepted a fingerprint-only reply: %v", err)
			}
		})
	}
}

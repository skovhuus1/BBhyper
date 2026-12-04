package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"virtualization-platform/backup-engine"
)

func TestS3ConnectionRequiresControllerIdentity(t *testing.T) {
	const host = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	request := backup.S3ConnectionRequest{RepositoryID: "2d8e6751-2403-405a-9b72-54b3a5abf7b0",
		Endpoint: "https://minio.example", Bucket: "backups", Region: "us-east-1",
		S3Credentials: backup.S3Credentials{AccessKey: "fixture-access", SecretKey: "fixture-secret"}}
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{26}, 32))
	handler, err := Handler(token, host, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		TestS3Connection: func(_ context.Context, id string, input backup.S3ConnectionRequest) (backup.S3RepositoryCheck, error) {
			if id != host || input != request {
				return backup.S3RepositoryCheck{}, VMError{"invalid_backup_s3_connection"}
			}
			return backup.S3RepositoryCheck{Ready: true, ProbeCleaned: true}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	plain := httptest.NewRequest(http.MethodPut, "/v1/backup-repository-s3-test/"+host, bytes.NewReader(body))
	plain.Header.Set("Authorization", "Bearer "+token)
	plain.Header.Set("X-BBHyper-Agent-ID", host)
	plain.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, plain)
	if response.Code != http.StatusForbidden || strings.Contains(response.Body.String(), request.SecretKey) {
		t.Fatalf("an unverified controller could use the secure S3 connection endpoint: %d", response.Code)
	}
	server, trust, identity := startTestAgentTLS(t, handler, true)
	client, err := NewClient(server.URL, token, trust, identity)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	result, err := client.TestS3Connection(t.Context(), host, request)
	if err != nil || !result.Ready || !result.ProbeCleaned {
		t.Fatalf("a verified controller could not test the S3 connection: %+v, %v", result, err)
	}
}

func TestSFTPRegistrationRequiresControllerIdentity(t *testing.T) {
	const host = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	request := backup.SFTPRegistrationRequest{SFTPConnectionRequest: backup.SFTPConnectionRequest{
		RepositoryID: "2d8e6751-2403-405a-9b72-54b3a5abf7b0", Host: "sftp.example.test", Port: 22,
		User: "fixture", RemotePath: "/backup", HostFingerprint: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		Password: "fixture-not-a-secret", BandwidthKiBps: 512,
	}, Name: "SFTP fixture", RecoveryIdentity: "fixture-not-a-recovery-key"}
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{26}, 32))
	handler, err := Handler(token, host, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		RegisterSFTPRepository: func(_ context.Context, id string, input backup.SFTPRegistrationRequest) (backup.SFTPRepositoryCheck, error) {
			if id != host || input != request {
				return backup.SFTPRepositoryCheck{}, VMError{"invalid_backup_sftp_registration"}
			}
			return backup.SFTPRepositoryCheck{Ready: true, ProbeCleaned: true}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	plain := httptest.NewRequest(http.MethodPut, "/v1/backup-repository-sftp-register/"+host, bytes.NewReader(body))
	plain.Header.Set("Authorization", "Bearer "+token)
	plain.Header.Set("X-BBHyper-Agent-ID", host)
	plain.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, plain)
	if response.Code != http.StatusForbidden || strings.Contains(response.Body.String(), request.Password) {
		t.Fatalf("an unverified controller could use the secure SFTP registration endpoint: %d", response.Code)
	}
	server, trust, identity := startTestAgentTLS(t, handler, true)
	client, err := NewClient(server.URL, token, trust, identity)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	result, err := client.RegisterSFTPRepository(t.Context(), host, request)
	if err != nil || !result.Ready || !result.ProbeCleaned {
		t.Fatalf("a verified controller could not register the SFTP repository: %+v, %v", result, err)
	}
}

func TestLocalBackupStorageRequiresControllerIdentity(t *testing.T) {
	const host = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	storage := backup.LocalBackupStorage{ID: "2d8e6751-2403-405a-9b72-54b3a5abf7b0", Name: "Local fixture", CapacityBytes: 2 << 30, FreeBytes: 1 << 30}
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{26}, 32))
	handler, err := Handler(token, host, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		ListLocalBackupStorage: func(_ context.Context, id string, _ struct{}) ([]backup.LocalBackupStorage, error) {
			if id != host {
				return nil, VMError{"invalid_backup_local_storage"}
			}
			return []backup.LocalBackupStorage{storage}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	plain := httptest.NewRequest(http.MethodPut, "/v1/backup-repository-local-storage/"+host, strings.NewReader("{}"))
	plain.Header.Set("Authorization", "Bearer "+token)
	plain.Header.Set("X-BBHyper-Agent-ID", host)
	plain.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, plain)
	if response.Code != http.StatusForbidden {
		t.Fatalf("an unverified controller could list local backup storage: %d", response.Code)
	}
	server, trust, identity := startTestAgentTLS(t, handler, true)
	client, err := NewClient(server.URL, token, trust, identity)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	result, err := client.ListLocalBackupStorage(t.Context(), host)
	if err != nil || len(result) != 1 || result[0] != storage {
		t.Fatalf("a verified controller could not list local backup storage: %+v, %v", result, err)
	}
}

func TestFTPSSetupRequiresControllerIdentity(t *testing.T) {
	const host = "40e1e2ca-4bfc-4ed8-9948-48406755809f"
	request := backup.FTPSRegistrationRequest{
		FTPSConnectionRequest: backup.FTPSConnectionRequest{RepositoryID: "2d8e6751-2403-405a-9b72-54b3a5abf7b0",
			FTPSLocation: backup.FTPSLocation{Host: "ftps.example.test", Port: 990, Mode: "implicit", Directory: "/backup data"},
			Username:     "fixture", Password: "fixture-not-a-password"},
		Name: "FTPS fixture", RecoveryIdentity: "fixture-not-a-recovery-key",
	}
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{26}, 32))
	check := backup.FTPSRepositoryCheck{Ready: true, ProbeCleaned: true}
	handler, err := Handler(token, host, nil, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		TestFTPSConnection: func(_ context.Context, id string, input backup.FTPSConnectionRequest) (backup.FTPSRepositoryCheck, error) {
			if id != host || input != request.FTPSConnectionRequest {
				return backup.FTPSRepositoryCheck{}, VMError{"invalid_backup_ftps_connection"}
			}
			return check, nil
		},
		RegisterFTPSRepository: func(_ context.Context, id string, input backup.FTPSRegistrationRequest) (backup.FTPSRepositoryCheck, error) {
			if id != host || input != request {
				return backup.FTPSRepositoryCheck{}, VMError{"invalid_backup_ftps_registration"}
			}
			return check, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct {
		operation string
		input     any
	}{
		{"test", request.FTPSConnectionRequest}, {"register", request},
	} {
		body, err := json.Marshal(entry.input)
		if err != nil {
			t.Fatal(err)
		}
		plain := httptest.NewRequest(http.MethodPut, "/v1/backup-repository-ftps-"+entry.operation+"/"+host, bytes.NewReader(body))
		plain.Header.Set("Authorization", "Bearer "+token)
		plain.Header.Set("X-BBHyper-Agent-ID", host)
		plain.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, plain)
		if response.Code != http.StatusForbidden || strings.Contains(response.Body.String(), request.Password) {
			t.Fatalf("unverified controller could use %s: %d", entry.operation, response.Code)
		}
	}
	server, trust, identity := startTestAgentTLS(t, handler, true)
	client, err := NewClient(server.URL, token, trust, identity)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if got, err := client.TestFTPSConnection(t.Context(), host, request.FTPSConnectionRequest); err != nil || got != check {
		t.Fatalf("verified controller could not test FTPS: %+v, %v", got, err)
	}
	if got, err := client.RegisterFTPSRepository(t.Context(), host, request); err != nil || got != check {
		t.Fatalf("verified controller could not register FTPS: %+v, %v", got, err)
	}
}

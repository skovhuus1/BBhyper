package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
	"golang.org/x/sys/unix"
)

func TestWebDAVConnection(ctx context.Context, request WebDAVConnectionRequest) (WebDAVRepositoryCheck, error) {
	if !request.Valid() {
		return WebDAVRepositoryCheck{}, ErrWebDAVRepository
	}
	work, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	profile := webDAVRepositoryProfile{ID: request.RepositoryID, Endpoint: request.Endpoint, Native: request.Native}
	remote, err := newWebDAVRepository(work, profile, request.WebDAVCredentials, []byte(request.CertificateAuthority))
	if err != nil {
		return WebDAVRepositoryCheck{}, err
	}
	defer remote.close()
	return remote.testSetup()
}

func RegisterWebDAVRepository(ctx context.Context, request WebDAVRegistrationRequest) (WebDAVRepositoryCheck, error) {
	return registerWebDAVRepository(ctx, ManagedRepositoriesDir, request)
}

func RegisterNativeBackupRepositoryFile(ctx context.Context, filename string) (WebDAVRepositoryCheck, error) {
	raw, err := readPrivateConfig(filename, WebDAVConnectionRequestLimit)
	if err != nil {
		return WebDAVRepositoryCheck{}, err
	}
	defer clear(raw)
	var request WebDAVRegistrationRequest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF || !request.Native {
		return WebDAVRepositoryCheck{}, ErrNativeBackupNode
	}
	return RegisterWebDAVRepository(ctx, request)
}

func registerWebDAVRepository(ctx context.Context, config string, request WebDAVRegistrationRequest) (WebDAVRepositoryCheck, error) {
	if !request.Valid() {
		return WebDAVRepositoryCheck{}, ErrWebDAVRepository
	}
	identity, err := age.ParseX25519Identity(strings.TrimSpace(request.RecoveryIdentity))
	if err != nil {
		return WebDAVRepositoryCheck{}, ErrManagedRepository
	}
	credentials, err := json.Marshal(request.WebDAVCredentials)
	if err != nil {
		return WebDAVRepositoryCheck{}, err
	}
	defer clear(credentials)
	secret := []byte(identity.String() + "\n")
	defer clear(secret)
	keyBase := filepath.Join(config, "."+request.RepositoryID)
	profile := webDAVRepositoryProfile{ID: request.RepositoryID, Name: request.Name, Endpoint: parseWebDAVEndpoint(request.Endpoint).String(),
		CredentialsFile: keyBase + ".webdav-auth", IdentityFile: keyBase + ".webdav-age"}
	pem := []byte(request.CertificateAuthority)
	if len(pem) != 0 {
		profile.CAFile = keyBase + ".webdav-ca"
	}
	work, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	profile.Native = request.Native
	remote, err := newWebDAVRepository(work, profile, request.WebDAVCredentials, pem)
	if err != nil {
		return WebDAVRepositoryCheck{}, err
	}
	defer remote.close()
	check, err := remote.testSetup()
	if err != nil {
		return check, err
	}
	if request.Native {
		profile.Endpoint, profile.CAFile = "", ""
		auth, err := json.Marshal(nativeWebDAVCredentials{Endpoint: remote.endpoint.String(),
			CertificateAuthority: request.CertificateAuthority, Token: request.Token})
		if err != nil {
			return check, err
		}
		defer clear(auth)
		return check, publishWebDAVProfile(config, profile, remote, func(registry *Repository) error {
			if err := saveSetupSecret(registry, profile.IdentityFile, secret); err != nil {
				return err
			}
			return replacePrivateBackupMetadata(registry, filepath.Base(profile.CredentialsFile), auth)
		})
	}
	return check, publishWebDAVProfile(config, profile, remote, func(registry *Repository) error {
		if err := saveSetupSecret(registry, profile.CredentialsFile, credentials); err != nil {
			return err
		}
		if err := saveSetupSecret(registry, profile.IdentityFile, secret); err != nil {
			return err
		}
		if len(pem) != 0 {
			return saveSetupSecret(registry, profile.CAFile, pem)
		}
		return nil
	})
}

func publishWebDAVProfile(config string, profile webDAVRepositoryProfile, remote *webDAVRepository, secrets func(*Repository) error) error {
	if err := os.MkdirAll(config, 0700); err != nil {
		return err
	}
	registry, err := openDirectory(config)
	if err != nil {
		return err
	}
	defer registry.Close()
	if err := tryBackupLock(registry.dir, unix.LOCK_EX); err != nil {
		return err
	}
	if err := checkRepositoryIDAvailable(registry.root, profile.ID, webDAVProfileSuffix); err != nil {
		return err
	}
	previous, err := loadWebDAVProfile(registry.root, profile.ID)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && previous != profile {
		return ErrManagedRepository
	}
	if profile.Native {
		if err := remote.checkMarker(false); err != nil {
			return err
		}
	}
	if err := secrets(registry); err != nil {
		return err
	}
	if !profile.Native {
		if err := remote.checkMarker(true); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	return publishMatchingMetadata(registry, profile.ID+webDAVProfileSuffix, raw)
}

func (r *webDAVRepository) testSetup() (check WebDAVRepositoryCheck, failure error) {
	available, err := r.available()
	if err != nil {
		return check, err
	}
	if err := r.checkMarker(false); errors.Is(err, os.ErrNotExist) {
		if err := r.ensureUnclaimed(); err != nil {
			return check, err
		}
	} else if err != nil {
		return check, err
	}
	first, second, target := webDAVStagingName(), webDAVStagingName(), webDAVStagingName()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 4*time.Second)
		defer cancel()
		if err := errors.Join(r.removeWithContext(cleanup, first), r.removeWithContext(cleanup, second), r.removeWithContext(cleanup, target)); err != nil {
			check.ProbeCleaned = false
			failure = errors.Join(failure, ErrWebDAVPublication, err)
		}
	}()
	var probe [16]byte
	rand.Read(probe[:])
	if err := r.put(first, bytes.NewReader(probe[:]), int64(len(probe))); err != nil {
		return check, err
	}
	if err := r.verifyBytes(first, probe[:]); err != nil {
		return check, errors.Join(ErrWebDAVPublication, err)
	}
	if err := r.move(first, target); err != nil {
		return check, errors.Join(ErrWebDAVPublication, err)
	}
	if err := r.put(second, strings.NewReader("second probe"), int64(len("second probe"))); err != nil {
		return check, err
	}
	if err := r.move(second, target); !errors.Is(err, os.ErrExist) {
		return check, errors.Join(ErrWebDAVPublication, err)
	}
	if err := r.verifyBytes(target, probe[:]); err != nil {
		return check, errors.Join(ErrWebDAVPublication, err)
	}
	return WebDAVRepositoryCheck{Ready: true, ProbeCleaned: true, AvailableBytes: available}, nil
}

func (r *webDAVRepository) publish(name, _ string, maximumBytes uint64, write func(io.Writer) error, verify func(string) error) error {
	staging := webDAVStagingName()
	defer func() { _ = r.remove(staging) }()
	file, err := os.CreateTemp("", ".bbhyper-dav-archive-")
	if err != nil {
		return err
	}
	defer file.Close()
	if err := os.Remove(file.Name()); err != nil {
		return err
	}
	if err := write(&webDAVArchiveWriter{ctx: r.ctx, file: file, remaining: maximumBytes}); err != nil {
		return err
	}
	length, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if err := r.put(staging, io.NewSectionReader(file, 0, length), length); err != nil {
		return err
	}
	if err := verify(staging); err != nil {
		return err
	}
	return r.move(staging, name)
}

type webDAVArchiveWriter struct {
	ctx       context.Context
	file      io.Writer
	remaining uint64
}

func (w *webDAVArchiveWriter) Write(data []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if uint64(len(data)) > w.remaining {
		return 0, ErrWebDAVPublication
	}
	n, err := w.file.Write(data)
	w.remaining -= uint64(n)
	return n, err
}

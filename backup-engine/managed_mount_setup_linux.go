package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
)

func managedMountPath(id string) string { return filepath.Join("/mnt/bbhyper-backups", id) }

func (p mountedRepositoryProfile) secretPath(kind string) string {
	return filepath.Join(ManagedRepositoriesDir, "."+p.ID+"."+string(p.kind)+"-"+kind)
}

func (p mountedRepositoryProfile) validManagedMount() bool {
	if p.MountPath != managedMountPath(p.ID) || p.IdentityFile != p.secretPath("age") {
		return false
	}
	switch p.kind {
	case mountedNFS:
		host, export, ok := strings.Cut(p.Source, ":/")
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
		request := NFSConnectionRequest{RepositoryID: p.ID, Host: host, Export: "/" + export, Version: p.Version, Security: p.Security}
		return ok && request.Valid() && request.source() == p.Source && p.CredentialsFile == ""
	case mountedSMB:
		host, share, ok := strings.Cut(strings.TrimPrefix(p.Source, "//"), "/")
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
		request := SMBConnectionRequest{RepositoryID: p.ID, Host: host, Share: share, Version: p.Version, Subdirectory: p.Subdirectory}
		return ok && request.validLocation() && request.source() == p.Source && p.Security == "ntlmssp" && p.CredentialsFile == p.secretPath("auth")
	default:
		return false
	}
}

func registerManagedMount(ctx context.Context, profile mountedRepositoryProfile, credentials []byte, recoveryIdentity string) (MountedRepositoryCheck, error) {
	identity, err := age.ParseX25519Identity(strings.TrimSpace(recoveryIdentity))
	if err != nil {
		return MountedRepositoryCheck{}, ErrManagedRepository
	}
	secret := []byte(identity.String() + "\n")
	defer clear(secret)
	profile.ManagedMount = true
	profile.IdentityFile = profile.secretPath("age")
	if credentials != nil {
		profile.CredentialsFile = profile.secretPath("auth")
	}
	result, err := probeManagedMount(ctx, profile, credentials, func(repository *mountedRepository) (MountedRepositoryTest, error) {
		return publishMountedRepository(ManagedRepositoriesDir, profile, repository, func(registry *Repository) error {
			if credentials != nil {
				if err := saveSetupSecret(registry, profile.CredentialsFile, credentials); err != nil {
					return err
				}
			}
			return saveSetupSecret(registry, profile.IdentityFile, secret)
		})
	})
	if err != nil {
		return MountedRepositoryCheck{}, err
	}
	// The profile is authoritative. A failed mount attempt is retried by the agent.
	activation, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if profile.checkCatalogMount() != nil {
		if err := startManagedMount(activation, profile, true); err != nil {
			slog.Warn("Could not activate managed backup mount", "repositoryId", profile.ID, "type", profile.kind, "error", err)
		}
	}
	return result, nil
}

func probeManagedMount(ctx context.Context, profile mountedRepositoryProfile, credentials []byte, probe func(*mountedRepository) (MountedRepositoryTest, error)) (check MountedRepositoryCheck, failure error) {
	if err := os.MkdirAll(ManagedRepositoriesDir, 0700); err != nil {
		return check, err
	}
	work, err := os.MkdirTemp(ManagedRepositoriesDir, ".mount-test-")
	if err != nil {
		return check, err
	}
	mountPath := filepath.Join(work, "share")
	credentialsFile := filepath.Join(work, "credentials")
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		defer cancel()
		_ = exec.CommandContext(cleanup, "/usr/bin/umount", "--", mountPath).Run()
		for _, item := range []string{credentialsFile, mountPath, work} {
			if err := os.Remove(item); err != nil && !errors.Is(err, os.ErrNotExist) {
				check.ProbeCleaned = false
				failure = errors.Join(failure, ErrMountPublication, err)
			}
		}
	}()
	profile.MountPath = mountPath
	if err := os.Mkdir(mountPath, 0700); err != nil {
		return check, err
	}
	if credentials != nil {
		if err := os.WriteFile(credentialsFile, credentials, 0600); err != nil {
			return check, err
		}
		profile.CredentialsFile = credentialsFile
	}
	// This probe runs in the agent's own mount namespace, which may not see
	// subsequent mounts made by the system manager.
	filesystem, options, connectionFailure := managedMountOptions(profile)
	if profile.kind == mountedSMB {
		// A connection test must authenticate even if the host already mounted this share.
		options += ",nosharesock"
	}
	if output, err := exec.CommandContext(ctx, "/usr/bin/mount", "-t", filesystem, "-o", options, "--", profile.Source, profile.MountPath).CombinedOutput(); err != nil {
		return check, fmt.Errorf("%w: mount: %w: %s", connectionFailure, err, strings.TrimSpace(string(output)))
	}
	remote, err := openMountedRepositoryDirectory(ctx, profile, false)
	if err != nil {
		return check, err
	}
	defer remote.close()
	if err := remote.checkSetupMarker(); err != nil {
		return check, err
	}
	result, err := probe(remote)
	if err != nil {
		return check, err
	}
	return MountedRepositoryCheck{Ready: true, ProbeCleaned: true, AvailableBytes: result.FreeBytes}, nil
}

func (r *mountedRepository) checkSetupMarker() error {
	if err := r.checkMarker(false); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for {
		names, err := r.dir.Readdirnames(100)
		for _, name := range names {
			id, archive := strings.CutSuffix(name, ".bbh.age")
			if archive && ValidID(id) || name == mountedNFS.marker() || name == mountedSMB.marker() || name == managedIdentity {
				return ErrManagedRepository
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func managedMountOptions(profile mountedRepositoryProfile) (filesystem, options string, failure error) {
	common := "rw,nosuid,nodev,noexec,vers=" + profile.Version + ",sec=" + profile.Security
	filesystem, options, failure = "nfs4", common+",hard,retry=0", ErrNFSConnection
	if profile.kind == mountedSMB {
		filesystem, failure = "cifs", ErrSMBConnection
		options = common + ",credentials=" + profile.CredentialsFile + ",cache=strict,strictsync,nodfs,uid=0,gid=0,file_mode=0600,dir_mode=0700"
		if !profile.AllowUnencryptedTransport {
			options += ",seal"
		}
	}
	return filesystem, options, failure
}

func startManagedMount(ctx context.Context, profile mountedRepositoryProfile, wait bool) error {
	filesystem, options, failure := managedMountOptions(profile)
	// Start the permanent mount in the host namespace. The filesystem type
	// and mount target have already been validated from the registered profile.
	args := []string{"--quiet", "--no-ask-password", "--collect", "--service-type=oneshot", "--unit=bbhyper-activate-backup-" + profile.ID,
		"--property=PrivateMounts=no", "--property=TimeoutStartSec=8s", "--property=TimeoutStopSec=3s"}
	if wait {
		args = append(args, "--wait", "--pipe")
	} else {
		args = append(args, "--no-block")
	}
	args = append(args, "--", "/usr/bin/mount", "--mkdir=0700", "-t", filesystem, "-o", options, "--", profile.Source, profile.MountPath)
	if output, err := exec.CommandContext(ctx, "/usr/bin/systemd-run", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%w: mount service: %w: %s", failure, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func RefreshManagedBackupMounts(ctx context.Context) {
	registry, err := openDirectory(ManagedRepositoriesDir)
	if err != nil {
		return
	}
	defer registry.Close()
	for ctx.Err() == nil {
		names, err := registry.dir.Readdirnames(100)
		for _, name := range names {
			for _, kind := range mountedRepositoryKinds {
				id, ok := strings.CutSuffix(name, kind.suffix())
				if !ok || !ValidID(id) {
					continue
				}
				profile, err := loadMountedProfile(registry.root, id, kind)
				if err == nil && profile.ManagedMount && profile.checkCatalogMount() != nil {
					_ = startManagedMount(ctx, profile, false)
				}
			}
		}
		if err != nil {
			return
		}
	}
}

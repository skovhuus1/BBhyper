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

const managedNFSMountRoot = "/mnt/bbhyper-backups"

func (p mountedRepositoryProfile) validManagedNFS() bool {
	host, export, ok := strings.Cut(p.Source, ":/")
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	request := NFSConnectionRequest{RepositoryID: p.ID, Host: host, Export: "/" + export, Version: p.Version, Security: p.Security}
	return p.kind == mountedNFS && ok && request.Valid() && request.source() == p.Source &&
		p.MountPath == filepath.Join(managedNFSMountRoot, p.ID) &&
		p.IdentityFile == filepath.Join(ManagedRepositoriesDir, "."+p.ID+".nfs-age")
}

func TestNFSConnection(ctx context.Context, input NFSConnectionRequest) (NFSRepositoryCheck, error) {
	if !input.Valid() {
		return NFSRepositoryCheck{}, ErrNFSConnection
	}
	return checkNFSExport(ctx, input, func(repository *mountedRepository) (MountedRepositoryTest, error) {
		return repository.test()
	})
}

func RegisterNFSRepository(ctx context.Context, input NFSRegistrationRequest) (NFSRepositoryCheck, error) {
	if !input.Valid() {
		return NFSRepositoryCheck{}, ErrNFSConnection
	}
	identity, err := age.ParseX25519Identity(strings.TrimSpace(input.RecoveryIdentity))
	if err != nil {
		return NFSRepositoryCheck{}, ErrManagedRepository
	}
	secret := []byte(identity.String() + "\n")
	defer clear(secret)
	profile := nfsMountProfile(input.NFSConnectionRequest, filepath.Join(managedNFSMountRoot, input.RepositoryID))
	profile.ManagedMount = true
	profile.Name = input.Name
	profile.IdentityFile = filepath.Join(ManagedRepositoriesDir, "."+profile.ID+".nfs-age")
	result, err := checkNFSExport(ctx, input.NFSConnectionRequest, func(repository *mountedRepository) (MountedRepositoryTest, error) {
		return publishMountedRepository(ManagedRepositoriesDir, profile, repository, func(registry *Repository) error {
			return saveSetupSecret(registry, profile.IdentityFile, secret)
		})
	})
	if err != nil {
		return NFSRepositoryCheck{}, err
	}
	// The profile is authoritative. A failed mount attempt is retried by the agent.
	activation, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if profile.checkCatalogMount() != nil {
		if err := startNFSMount(activation, profile, true); err != nil {
			slog.Warn("Could not activate managed NFS backup mount", "repositoryId", profile.ID, "error", err)
		}
	}
	return result, nil
}

func nfsMountProfile(input NFSConnectionRequest, mountPath string) mountedRepositoryProfile {
	return mountedRepositoryProfile{kind: mountedNFS, ID: input.RepositoryID, MountPath: mountPath,
		Source: input.source(), Version: input.Version, Security: input.Security}
}

func checkNFSExport(ctx context.Context, input NFSConnectionRequest, probe func(*mountedRepository) (MountedRepositoryTest, error)) (check NFSRepositoryCheck, failure error) {
	if err := os.MkdirAll(ManagedRepositoriesDir, 0700); err != nil {
		return check, err
	}
	mountPath, err := os.MkdirTemp(ManagedRepositoriesDir, ".nfs-test-")
	if err != nil {
		return check, err
	}
	profile := nfsMountProfile(input, mountPath)
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		defer cancel()
		_ = exec.CommandContext(cleanup, "/usr/bin/umount", "--", mountPath).Run()
		if err := os.Remove(mountPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			check.ProbeCleaned = false
			failure = errors.Join(failure, ErrMountPublication, err)
		}
	}()
	// This probe runs in the agent's own mount namespace, which may not see
	// subsequent mounts made by the system manager.
	options := nfsMountOptions(profile)
	if output, err := exec.CommandContext(ctx, "/usr/bin/mount", "-t", "nfs4", "-o", options, "--", profile.Source, profile.MountPath).CombinedOutput(); err != nil {
		return check, fmt.Errorf("%w: mount: %w: %s", ErrNFSConnection, err, strings.TrimSpace(string(output)))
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
	return NFSRepositoryCheck{Ready: true, ProbeCleaned: true, AvailableBytes: result.FreeBytes}, nil
}

func (r *mountedRepository) checkSetupMarker() error {
	if err := r.checkMarker(false); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for {
		names, err := r.dir.Readdirnames(100)
		for _, name := range names {
			id, archive := strings.CutSuffix(name, ".bbh.age")
			if archive && ValidID(id) || name == mountedSMB.marker() || name == managedIdentity {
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

func nfsMountOptions(profile mountedRepositoryProfile) string {
	return "rw,nosuid,nodev,noexec,hard,retry=0,vers=" + profile.Version + ",sec=" + profile.Security
}

func startNFSMount(ctx context.Context, profile mountedRepositoryProfile, wait bool) error {
	// Start the permanent mount in the host namespace. The filesystem type
	// and mount target have already been validated from the registered profile.
	args := []string{"--quiet", "--no-ask-password", "--collect", "--service-type=oneshot", "--unit=bbhyper-activate-backup-" + profile.ID,
		"--property=PrivateMounts=no", "--property=TimeoutStartSec=8s", "--property=TimeoutStopSec=3s"}
	if wait {
		args = append(args, "--wait", "--pipe")
	} else {
		args = append(args, "--no-block")
	}
	args = append(args, "--", "/usr/bin/mount", "--mkdir=0700", "-t", "nfs4", "-o", nfsMountOptions(profile), "--", profile.Source, profile.MountPath)
	if output, err := exec.CommandContext(ctx, "/usr/bin/systemd-run", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%w: mount service: %w: %s", ErrNFSConnection, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func RefreshManagedNFSMounts(ctx context.Context) {
	registry, err := openDirectory(ManagedRepositoriesDir)
	if err != nil {
		return
	}
	defer registry.Close()
	for ctx.Err() == nil {
		names, err := registry.dir.Readdirnames(100)
		for _, name := range names {
			id, ok := strings.CutSuffix(name, mountedNFS.suffix())
			if !ok || !ValidID(id) {
				continue
			}
			profile, err := loadMountedProfile(registry.root, id, mountedNFS)
			if err == nil && profile.ManagedMount && profile.checkCatalogMount() != nil {
				_ = startNFSMount(ctx, profile, false)
			}
		}
		if err != nil {
			return
		}
	}
}

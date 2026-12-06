package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

const managedIdentity = "bbhyper-repository-id"

func RegisterManagedRepository(input ManagedRepository) error {
	return registerManagedRepository(ManagedRepositoriesDir, input)
}

func registerManagedRepository(config string, input ManagedRepository) error {
	if !input.valid() {
		return ErrRepository
	}
	repository, err := OpenRepository(input.Path)
	if err != nil {
		return err
	}
	defer repository.Close()
	return publishLocalRepository(config, input, repository, nil)
}

func publishLocalRepository(config string, input ManagedRepository, repository *Repository, prepare func() error) error {
	if err := os.MkdirAll(config, 0700); err != nil {
		return err
	}
	registry, err := openDirectory(config)
	if err != nil {
		return err
	}
	defer registry.Close()
	if err := unix.Flock(int(registry.dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	if err := checkRepositoryIDAvailable(registry.root, input.ID, ".json"); err != nil {
		return err
	}
	if existing, err := readManagedRepository(registry.root, input.ID); err == nil {
		if existing != input {
			return ErrManagedRepository
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := publishMatchingMetadata(repository, managedIdentity, []byte(input.ID)); err != nil {
		return err
	}
	if prepare != nil {
		if err := prepare(); err != nil {
			return err
		}
	}
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	return publishMatchingMetadata(registry, input.ID+".json", data)
}

func publishMatchingMetadata(repository *Repository, name string, data []byte) error {
	err := publishMetadata(repository.dir, name, data)
	if !errors.Is(err, os.ErrExist) {
		return err
	}
	actual, err := readMetadata(repository.root, name, 8192)
	if err != nil {
		return err
	}
	if !bytes.Equal(actual, data) {
		return ErrManagedRepository
	}
	return repository.dir.Sync()
}

func (r ManagedRepository) valid() bool {
	_, isExternalPath := externalBackupMountRoot(r.Path)
	return ValidID(r.ID) && validRepositoryName(r.Name) && filepath.IsAbs(r.Path) &&
		filepath.Clean(r.Path) == r.Path && len(r.Path) <= 4096 && (r.StorageFingerprint == "" || digestPattern.MatchString(r.StorageFingerprint)) &&
		(!r.ExternalDrive || (isExternalPath && r.StorageFingerprint != ""))
}

func readManagedRepository(config *os.Root, id string) (ManagedRepository, error) {
	var result ManagedRepository
	raw, err := readMetadata(config, id+".json", 8192)
	if err != nil {
		return result, err
	}
	if err := json.Unmarshal(raw, &result); err != nil || !result.valid() || result.ID != id {
		return ManagedRepository{}, ErrRepository
	}
	return result, nil
}

func openManagedRepository(config *os.Root, id string) (*Repository, error) {
	descriptor, err := readManagedRepository(config, id)
	if err != nil {
		return nil, err
	}
	return descriptor.open()
}

func OpenRegisteredRepository(id string) (*Repository, error) {
	if !ValidID(id) {
		return nil, ErrManagedRepository
	}
	registry, err := openDirectory(ManagedRepositoriesDir)
	if err != nil {
		return nil, err
	}
	defer registry.Close()
	return openManagedRepository(registry.root, id)
}

func (r ManagedRepository) open() (*Repository, error) {
	repository, err := OpenRepository(r.Path)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrManagedRepository, err)
	}
	if r.StorageFingerprint != "" {
		// Verification and restore can read the original repository from a
		// read-only service namespace without changing its storage identity.
		fingerprint, _, err := localFilesystem(repository.dir, true)
		if err != nil || fingerprint != r.StorageFingerprint {
			repository.Close()
			return nil, errors.Join(ErrManagedRepository, ErrLocalBackupStorage, err)
		}
	}
	if r.ExternalDrive {
		mount, _ := externalBackupMountRoot(r.Path)
		if !verifiedExternalBackupMount(mount, repository.dir) {
			repository.Close()
			return nil, errors.Join(ErrManagedRepository, ErrLocalBackupStorage)
		}
	}
	id, err := readMetadata(repository.root, managedIdentity, 128)
	if err != nil || string(id) != r.ID {
		repository.Close()
		return nil, ErrManagedRepository
	}
	return repository, nil
}

func ReadManagedCatalog(ctx context.Context, query CatalogQuery) (Catalog, error) {
	return readManagedCatalog(ctx, ManagedRepositoriesDir, query)
}

func readManagedCatalog(ctx context.Context, config string, query CatalogQuery) (Catalog, error) {
	catalog := Catalog{RepositoryID: query.RepositoryID, PointID: query.PointID}
	if !query.Valid() {
		return catalog, ErrRepository
	}
	registry, err := openDirectory(config)
	if errors.Is(err, os.ErrNotExist) && query.RepositoryID == "" {
		catalog.Repositories = []RepositorySummary{}
		return catalog, nil
	}
	if err != nil {
		return catalog, err
	}
	defer registry.Close()
	if query.RepositoryID == "" {
		catalog.Repositories, err = listManagedRepositories(ctx, registry)
		return catalog, err
	}
	repository, err := openManagedRepository(registry.root, query.RepositoryID)
	if err != nil {
		return catalog, err
	}
	defer repository.Close()
	if query.PointID == "" {
		points, err := repository.pointSummaries(ctx, query.VMID)
		if err != nil {
			return catalog, err
		}
		catalog.Points, catalog.NextOffset = catalogPage(points, query)
		return catalog, nil
	}
	point, err := repository.OpenPoint(query.PointID)
	if err != nil {
		return catalog, err
	}
	defer point.Close()
	if query.ExpectedManifestSHA256 != "" && point.SHA256 != query.ExpectedManifestSHA256 {
		return catalog, ErrIntegrity
	}
	reports, err := repository.RestoreReports(point)
	if err != nil {
		return catalog, err
	}
	page, next := catalogPage(reports, query)
	catalog.Reports = make([]CatalogReport, 0, len(page))
	for _, report := range page {
		catalog.Reports = append(catalog.Reports, CatalogReport{
			ID: report.ID, StartedAt: report.StartedAt, FinishedAt: report.FinishedAt,
			BackupCompleted: report.BackupCompleted, IntegrityVerified: report.IntegrityVerified,
			BootVerified: report.BootVerified, GuestAgentVerified: report.GuestAgentVerified,
			RestoreTested: report.RestoreTested, ApplicationHealthStatus: report.ApplicationHealthStatus,
			CleanupCompleted: report.CleanupCompleted, Failed: report.Error != "",
		})
	}
	catalog.NextOffset = next
	return catalog, nil
}

func listManagedRepositories(ctx context.Context, registry *Repository) ([]RepositorySummary, error) {
	entries, err := registry.dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	result := make([]RepositorySummary, 0)
entries:
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if id, ok := strings.CutSuffix(entry.Name(), sftpProfileSuffix); ok && ValidID(id) {
			profile, err := loadSFTPProfile(registry.root, id)
			if err != nil {
				return nil, err
			}
			result = append(result, RepositorySummary{ID: id, Name: profile.Name, Kind: "sftp", Available: true, FormatVersion: Version})
			continue
		}
		if id, ok := strings.CutSuffix(entry.Name(), s3ProfileSuffix); ok && ValidID(id) {
			profile, err := loadS3Profile(registry.root, id)
			if err != nil {
				return nil, err
			}
			result = append(result, RepositorySummary{ID: id, Name: profile.Name, Kind: "s3", Available: true, FormatVersion: Version})
			continue
		}
		if id, ok := strings.CutSuffix(entry.Name(), webDAVProfileSuffix); ok && ValidID(id) {
			profile, err := loadWebDAVProfile(registry.root, id)
			if err != nil {
				return nil, err
			}
			kind := "webdav"
			if profile.Native {
				kind = "bbhyper"
			}
			result = append(result, RepositorySummary{ID: id, Name: profile.Name, Kind: kind, Available: true, FormatVersion: Version})
			continue
		}
		if id, ok := strings.CutSuffix(entry.Name(), ftpsProfileSuffix); ok && ValidID(id) {
			profile, err := loadFTPSProfile(registry.root, id)
			if err != nil {
				return nil, err
			}
			result = append(result, RepositorySummary{ID: id, Name: profile.Name, Kind: "ftps", Available: true, FormatVersion: Version})
			continue
		}
		if id, ok := strings.CutSuffix(entry.Name(), rsyncProfileSuffix); ok && ValidID(id) {
			profile, err := loadRsyncProfile(registry.root, id)
			if err != nil {
				return nil, err
			}
			result = append(result, RepositorySummary{ID: id, Name: profile.Name, Kind: "rsync", Available: true, FormatVersion: Version})
			continue
		}
		for _, kind := range mountedRepositoryKinds {
			id, ok := strings.CutSuffix(entry.Name(), kind.suffix())
			if !ok || !ValidID(id) {
				continue
			}
			profile, err := loadMountedProfile(registry.root, id, kind)
			if err != nil {
				return nil, err
			}
			item := RepositorySummary{ID: id, Name: profile.Name, Kind: string(kind)}
			if profile.checkCatalogMount() == nil {
				item.Available, item.FormatVersion = true, Version
			}
			result = append(result, item)
			continue entries
		}
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !ValidID(id) {
			continue
		}
		descriptor, err := readManagedRepository(registry.root, id)
		if err != nil {
			return nil, err
		}
		item := RepositorySummary{ID: id, Name: descriptor.Name, ExternalDrive: descriptor.ExternalDrive}
		if repository, err := descriptor.open(); err == nil {
			item.Available, item.FormatVersion = true, Version
			var stat unix.Statfs_t
			if unix.Fstatfs(int(repository.dir.Fd()), &stat) == nil {
				item.CapacityBytes = stat.Blocks * uint64(stat.Bsize)
				item.FreeBytes = stat.Bavail * uint64(stat.Bsize)
				if maximum, err := repository.capacityLimit(); err == nil && maximum != 0 {
					used, err := storedBackupBytes(ctx, repository.root)
					if err != nil {
						repository.Close()
						return nil, err
					}
					item.CapacityBytes = min(item.CapacityBytes, maximum)
					item.FreeBytes = min(item.FreeBytes, item.CapacityBytes-min(used, item.CapacityBytes))
				}
			}
			repository.Close()
		}
		result = append(result, item)
	}
	slices.SortFunc(result, func(a, b RepositorySummary) int {
		if a.Name == b.Name {
			return strings.Compare(a.ID, b.ID)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return result, nil
}

func (r *Repository) pointSummaries(ctx context.Context, vmID string) ([]PointSummary, error) {
	lease, err := r.lockReaders(unix.LOCK_SH)
	if err != nil {
		return nil, err
	}
	defer lease.Close()
	ids, err := r.pointIDs()
	if err != nil {
		return nil, err
	}
	result := make([]PointSummary, 0)
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		item := PointSummary{ID: id}
		if point, err := r.openPointDirectory(id, id); err == nil {
			if vmID != "" && point.Manifest.VMID != vmID {
				point.Close()
				continue
			}
			var definition struct {
				Name                      string                `json:"name"`
				AdditionalNetworkAdapters []PointNetworkAdapter `json:"additionalNetworkAdapters"`
			}
			if json.Unmarshal(point.Manifest.Definition, &definition) == nil {
				if len(definition.Name) <= 1024 {
					item.VMName = definition.Name
				}
				if validPointNetworkAdapters(definition.AdditionalNetworkAdapters) {
					item.AdditionalNetworkAdapters = definition.AdditionalNetworkAdapters
				}
			}
			item.VMID, item.VirtualBytes = point.Manifest.VMID, point.Manifest.VirtualBytes
			if point.Manifest.ChunkedDisk != nil {
				item.Mode = point.Manifest.ChunkedDisk.Mode
			}
			item.CreatedAt, item.ManifestSHA256, item.Readable = &point.Manifest.CreatedAt, point.SHA256, true
			point.Close()
		}
		if vmID != "" && !item.Readable {
			continue
		}
		result = append(result, item)
	}
	slices.SortFunc(result, func(a, b PointSummary) int {
		if a.Readable != b.Readable {
			if a.Readable {
				return -1
			}
			return 1
		}
		if a.Readable {
			if order := b.CreatedAt.Compare(*a.CreatedAt); order != 0 {
				return order
			}
		}
		return strings.Compare(a.ID, b.ID)
	})
	return result, nil
}

func catalogPage[T any](items []T, query CatalogQuery) ([]T, *int) {
	start := min(query.Offset, len(items))
	end := min(start+query.Limit, len(items))
	if end < len(items) {
		return items[start:end], &end
	}
	return items[start:end], nil
}

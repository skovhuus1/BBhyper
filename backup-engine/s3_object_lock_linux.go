package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

var ErrS3ObjectLock = errors.New("the S3 repository could not confirm COMPLIANCE retention for the exact object versions")

func (r *s3Repository) bucketObjectLock() (*bool, *types.DefaultRetention, error) {
	result, err := r.client.GetObjectLockConfiguration(r.ctx, &s3.GetObjectLockConfigurationInput{Bucket: aws.String(r.profile.Bucket)})
	if s3ErrorCode(err) == "ObjectLockConfigurationNotFoundError" {
		return aws.Bool(false), nil, nil
	}
	if err != nil {
		return nil, nil, s3OperationError("read bucket Object Lock configuration", err)
	}
	config := result.ObjectLockConfiguration
	if config == nil {
		return nil, nil, nil
	}
	var retention *types.DefaultRetention
	if config.Rule != nil {
		retention = config.Rule.DefaultRetention
	}
	return aws.Bool(config.ObjectLockEnabled == types.ObjectLockEnabledEnabled), retention, nil
}

func (r *s3Repository) immutableDeadline() (time.Time, error) {
	enabled, defaults, err := r.bucketObjectLock()
	if err != nil || enabled == nil || !*enabled {
		return time.Time{}, errors.Join(ErrS3ObjectLock, err)
	}
	now := time.Now().UTC().Truncate(time.Second).Add(time.Second)
	deadline := now.AddDate(0, 0, int(r.profile.ImmutableDays))
	if defaults != nil {
		defaultDeadline := now.AddDate(int(aws.ToInt32(defaults.Years)), 0, int(aws.ToInt32(defaults.Days)))
		if defaultDeadline.After(deadline) {
			deadline = defaultDeadline
		}
	}
	return deadline, nil
}

func (r *s3Repository) objectRetention(key, version string) (*types.ObjectLockRetention, error) {
	if version == "" || version == "null" {
		return nil, ErrS3ObjectLock
	}
	result, err := r.client.GetObjectRetention(r.ctx, &s3.GetObjectRetentionInput{Bucket: aws.String(r.profile.Bucket),
		Key: aws.String(key), VersionId: aws.String(version)})
	if s3ErrorCode(err) == "NoSuchObjectLockConfiguration" || s3ErrorCode(err) == "ObjectLockConfigurationNotFoundError" {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Join(ErrS3ObjectLock, s3OperationError("read object retention", err))
	}
	return result.Retention, nil
}

func (r *s3Repository) ensureImmutableVersion(key, version string, until time.Time) (time.Time, error) {
	existing, err := r.objectRetention(key, version)
	if err != nil {
		return time.Time{}, err
	}
	if existing != nil {
		previous := aws.ToTime(existing.RetainUntilDate)
		if !previous.Before(until) {
			if existing.Mode == types.ObjectLockRetentionModeCompliance {
				return previous, nil
			}
			until = previous
		}
	}
	_, err = r.client.PutObjectRetention(r.ctx, &s3.PutObjectRetentionInput{Bucket: aws.String(r.profile.Bucket),
		Key: aws.String(key), VersionId: aws.String(version), Retention: &types.ObjectLockRetention{
			Mode: types.ObjectLockRetentionModeCompliance, RetainUntilDate: aws.Time(until),
		}})
	if err != nil {
		return time.Time{}, errors.Join(ErrS3ObjectLock, s3OperationError("set object retention", err))
	}
	return r.confirmImmutableVersion(key, version, until)
}

func (r *s3Repository) confirmImmutableVersion(key, version string, until time.Time) (time.Time, error) {
	retention, err := r.objectRetention(key, version)
	if err != nil {
		return time.Time{}, err
	}
	if retention == nil || retention.Mode != types.ObjectLockRetentionModeCompliance || retention.RetainUntilDate == nil || retention.RetainUntilDate.Before(until) {
		return time.Time{}, ErrS3ObjectLock
	}
	return retention.RetainUntilDate.UTC(), nil
}

func (r *s3Repository) objectVersions(key string) ([]s3ArchiveRef, error) {
	pager := s3.NewListObjectVersionsPaginator(r.client, &s3.ListObjectVersionsInput{
		Bucket: aws.String(r.profile.Bucket), Prefix: aws.String(key), MaxKeys: aws.Int32(256),
	})
	var versions []s3ArchiveRef
	for page := 0; pager.HasMorePages(); page++ {
		if page == 8 {
			return nil, fmt.Errorf("%w: too many versions for one recovery record", ErrS3Repository)
		}
		items, err := pager.NextPage(r.ctx)
		if err != nil {
			return nil, s3OperationError("list exact object versions", err)
		}
		for _, version := range items.Versions {
			if aws.ToString(version.Key) == key && aws.ToString(version.VersionId) != "null" {
				versions = append(versions, s3ArchiveRef{VersionID: aws.ToString(version.VersionId), ETag: aws.ToString(version.ETag)})
			}
		}
	}
	return versions, nil
}

func (r *s3Repository) matchingMarkerVersion(key string, want []byte) (string, error) {
	versions, err := r.objectVersions(key)
	if err != nil {
		return "", err
	}
	for i := len(versions) - 1; i >= 0; i-- {
		ref := versions[i]
		if ref.VersionID == "" {
			continue
		}
		data, err := r.readSmall(key, ref, 64)
		if err == nil && bytes.Equal(data, want) {
			return ref.VersionID, nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, ErrIntegrity) {
			return "", err
		}
	}
	if len(versions) == 0 {
		return "", os.ErrNotExist
	}
	return "", ErrS3Repository
}

func (r *s3Repository) publishImmutablePointer(name, manifest string, ref s3ArchiveRef) error {
	archive := r.archiveKey(ref.ArchiveID)
	until, err := r.immutableDeadline()
	if err != nil {
		r.removeS3Object(archive, ref.VersionID)
		return err
	}
	marker := r.base + "repository"
	version, err := r.matchingMarkerVersion(marker, []byte(r.profile.ID+"\n"))
	if err == nil {
		_, err = r.ensureImmutableVersion(marker, version, until)
	}
	if err != nil {
		r.removeS3Object(archive, ref.VersionID)
		return err
	}
	if _, err := r.ensureImmutableVersion(archive, ref.VersionID, until); err != nil {
		return err
	}
	ref.RepositoryID, ref.ManifestSHA256 = r.profile.ID, manifest
	data, err := json.Marshal(ref)
	if err != nil {
		return err
	}
	key := r.base + "points/" + name
	published, err := r.putSmallRetained(key, data, until)
	if err == nil {
		if _, err := r.confirmImmutableVersion(key, published.VersionID, until); err != nil {
			return err
		}
		r.protectedUntil = until
		return nil
	}
	// An interrupted response may follow a committed, protected manifest.
	existing, protected, lookupErr := r.readImmutablePointer(name, manifest)
	if lookupErr == nil {
		if existing != ref {
			return os.ErrExist
		}
		if !protected.Before(until) {
			r.protectedUntil = protected
			return nil
		}
	}
	return err
}

func (r *s3Repository) readImmutablePointer(name, manifest string) (s3ArchiveRef, time.Time, error) {
	key := r.base + "points/" + name
	versions, err := r.objectVersions(key)
	if err != nil {
		return s3ArchiveRef{}, time.Time{}, err
	}
	if len(versions) == 0 {
		return s3ArchiveRef{}, time.Time{}, os.ErrNotExist
	}
	// Visit older versions first so a replacement or delete marker cannot redirect a recovery.
	for i := len(versions) - 1; i >= 0; i-- {
		version := versions[i]
		ref, err := r.readPointer(key, version)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrIntegrity) {
			continue
		}
		if err != nil {
			return s3ArchiveRef{}, time.Time{}, err
		}
		if ref.RepositoryID != r.profile.ID || ref.ManifestSHA256 != manifest {
			continue
		}
		pointerUntil, err := r.confirmImmutableVersion(key, version.VersionID, time.Time{})
		if err != nil {
			return s3ArchiveRef{}, time.Time{}, err
		}
		archiveUntil, err := r.confirmImmutableVersion(r.archiveKey(ref.ArchiveID), ref.VersionID, time.Time{})
		if err != nil {
			return s3ArchiveRef{}, time.Time{}, err
		}
		if archiveUntil.Before(pointerUntil) {
			pointerUntil = archiveUntil
		}
		return ref, pointerUntil, nil
	}
	return s3ArchiveRef{}, time.Time{}, ErrIntegrity
}

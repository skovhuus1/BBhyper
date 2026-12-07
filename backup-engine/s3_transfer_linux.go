package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

type s3ArchiveRef struct {
	ArchiveID      string `json:"archiveId"`
	ETag           string `json:"etag"`
	VersionID      string `json:"versionId,omitempty"`
	RepositoryID   string `json:"repositoryId,omitempty"`
	ManifestSHA256 string `json:"manifestSha256,omitempty"`
}

func (ref s3ArchiveRef) valid() bool {
	if len(ref.ArchiveID) != 32 || ref.ArchiveID != strings.ToLower(ref.ArchiveID) || ref.ETag == "" ||
		len(ref.ETag) > 256 || len(ref.VersionID) > 1024 {
		return false
	}
	if (ref.RepositoryID != "" || ref.ManifestSHA256 != "") &&
		(!ValidID(ref.RepositoryID) || !digestPattern.MatchString(ref.ManifestSHA256) || ref.VersionID == "" || ref.VersionID == "null") {
		return false
	}
	_, err := hex.DecodeString(ref.ArchiveID)
	return err == nil && strings.IndexFunc(ref.ETag+ref.VersionID, unicode.IsControl) < 0
}

func (r *s3Repository) checkDestination() error {
	_, err := r.client.ListObjectsV2(r.ctx, &s3.ListObjectsV2Input{
		Bucket: aws.String(r.profile.Bucket), Prefix: aws.String(r.base), MaxKeys: aws.Int32(1),
	})
	return s3OperationError("list backup repository", err)
}

func (r *s3Repository) checkMarker(create bool) error {
	key := r.base + "repository"
	want := []byte(r.profile.ID + "\n")
	verify := func() error {
		data, err := r.readSmall(key, s3ArchiveRef{}, 64)
		if r.profile.ImmutableDays != 0 && (errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrIntegrity) || err == nil && !bytes.Equal(data, want)) {
			_, versionErr := r.matchingMarkerVersion(key, want)
			if err == nil && errors.Is(versionErr, os.ErrNotExist) {
				return ErrS3Repository
			}
			return versionErr
		}
		if err != nil {
			return err
		}
		if !bytes.Equal(data, want) {
			return ErrS3Repository
		}
		return nil
	}
	if err := verify(); !errors.Is(err, os.ErrNotExist) || !create {
		return err
	}
	if err := r.ensureEmptyRepositoryData(); err != nil {
		if errors.Is(err, errS3RepositoryDataExists) {
			if err := verify(); !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return err
	}
	if _, err := r.putSmall(key, want); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return verify()
}

var errS3RepositoryDataExists = errors.New("the S3 namespace already contains backup objects")

func (r *s3Repository) ensureEmptyRepositoryData() error {
	for _, folder := range []string{"points/", "archives/", s3PlatformMetadataPrefix} {
		listing, err := r.client.ListObjectsV2(r.ctx, &s3.ListObjectsV2Input{
			Bucket: aws.String(r.profile.Bucket), Prefix: aws.String(r.base + folder), MaxKeys: aws.Int32(1),
		})
		if err != nil {
			return s3OperationError("check repository namespace", err)
		}
		if len(listing.Contents) != 0 {
			return errors.Join(ErrS3Repository, errS3RepositoryDataExists)
		}
	}
	return nil
}

func (r *s3Repository) archiveKey(id string) string { return r.base + "archives/" + id + ".bbh.age" }

func (r *s3Repository) publish(name, manifest string, maximumBytes uint64, write func(io.Writer) error, verify func(string) error) error {
	var random [16]byte
	rand.Read(random[:])
	id := hex.EncodeToString(random[:])
	ref, err := r.uploadArchive(id, maximumBytes, write)
	if err != nil {
		return err
	}
	if !ref.valid() {
		r.removeS3Object(r.archiveKey(id), ref.VersionID)
		return ErrS3Repository
	}
	r.staging = &ref
	defer func() { r.staging = nil }()
	if err := verify(ref.ArchiveID); err != nil {
		r.removeS3Object(r.archiveKey(id), ref.VersionID)
		return err
	}
	if r.profile.ImmutableDays != 0 {
		return r.publishImmutablePointer(name, manifest, ref)
	}
	data, err := json.Marshal(ref)
	if err != nil {
		r.removeS3Object(r.archiveKey(id), ref.VersionID)
		return err
	}
	if _, err := r.putSmall(r.base+"points/"+name, data); err != nil {
		// A failed response may follow a committed pointer. Remove our archive
		// only when the current pointer proves that a different archive won.
		if exists, err := r.readArchiveRef(name); err == nil {
			if exists == ref {
				return nil
			}
			if exists.ArchiveID != ref.ArchiveID {
				r.removeS3Object(r.archiveKey(id), ref.VersionID)
				return os.ErrExist
			}
		}
		return err
	}
	return nil
}

func (r *s3Repository) readArchiveRef(name string) (s3ArchiveRef, error) {
	return r.readPointer(r.base+"points/"+name, s3ArchiveRef{})
}

func (r *s3Repository) readPointer(key string, version s3ArchiveRef) (s3ArchiveRef, error) {
	data, err := r.readSmall(key, version, 4096)
	if err != nil {
		return s3ArchiveRef{}, err
	}
	var ref s3ArchiveRef
	if err := json.Unmarshal(data, &ref); err != nil || !ref.valid() {
		return s3ArchiveRef{}, ErrIntegrity
	}
	encoded, err := json.Marshal(ref)
	if err != nil || !bytes.Equal(data, encoded) {
		return s3ArchiveRef{}, ErrIntegrity
	}
	return ref, nil
}

func (r *s3Repository) readPoint(name string, input VerificationRequest, stage *Stage) (Manifest, error) {
	r.protectedUntil = time.Time{}
	var ref s3ArchiveRef
	if r.staging != nil && name == r.staging.ArchiveID {
		ref = *r.staging
	} else {
		if name != offsiteObjectName(input.PointID) {
			return Manifest{}, ErrIntegrity
		}
		var err error
		if r.profile.ImmutableDays != 0 {
			ref, r.protectedUntil, err = r.readImmutablePointer(name, input.ManifestSHA256)
		} else {
			ref, err = r.readArchiveRef(name)
		}
		if err != nil {
			return Manifest{}, err
		}
	}
	file, err := r.getObject(r.archiveKey(ref.ArchiveID), ref)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrExist) {
		return Manifest{}, ErrIntegrity
	}
	if err != nil {
		return Manifest{}, err
	}
	defer file.Close()
	return readOffsiteArchive(r.ctx, file, input.PointID, input.ManifestSHA256, stage, r.keys.identities...)
}

func (r *s3Repository) putSmall(key string, data []byte) (s3ArchiveRef, error) {
	return r.putSmallRetained(key, data, time.Time{})
}

func (r *s3Repository) putSmallRetained(key string, data []byte, until time.Time) (s3ArchiveRef, error) {
	input := &s3.PutObjectInput{
		Bucket: aws.String(r.profile.Bucket), Key: aws.String(key), Body: bytes.NewReader(data),
		ContentLength: aws.Int64(int64(len(data))), IfNoneMatch: aws.String("*"), ContentType: aws.String("application/octet-stream"),
	}
	if !until.IsZero() {
		input.ObjectLockMode = types.ObjectLockModeCompliance
		input.ObjectLockRetainUntilDate = aws.Time(until)
		input.ChecksumAlgorithm = types.ChecksumAlgorithmSha256
	}
	result, err := r.client.PutObject(r.ctx, input)
	if err != nil {
		return s3ArchiveRef{}, objectS3Error("publish object", err)
	}
	return s3ArchiveRef{ETag: aws.ToString(result.ETag), VersionID: aws.ToString(result.VersionId)}, nil
}

func (r *s3Repository) getObject(key string, ref s3ArchiveRef) (io.ReadCloser, error) {
	input := &s3.GetObjectInput{Bucket: aws.String(r.profile.Bucket), Key: aws.String(key)}
	if ref.ETag != "" {
		input.IfMatch = aws.String(ref.ETag)
	}
	if ref.VersionID != "" {
		input.VersionId = aws.String(ref.VersionID)
	}
	result, err := r.client.GetObject(r.ctx, input)
	if err != nil {
		return nil, objectS3Error("read object", err)
	}
	if (ref.ETag != "" && aws.ToString(result.ETag) != ref.ETag) ||
		(ref.VersionID != "" && aws.ToString(result.VersionId) != ref.VersionID) {
		result.Body.Close()
		return nil, ErrIntegrity
	}
	return result.Body, nil
}

func (r *s3Repository) readSmall(key string, ref s3ArchiveRef, limit int64) ([]byte, error) {
	file, err := r.getObject(key, ref)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, ErrIntegrity
	}
	return data, nil
}

func (r *s3Repository) removeS3Object(key, version string) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 10*time.Second)
	defer cancel()
	input := &s3.DeleteObjectInput{Bucket: aws.String(r.profile.Bucket), Key: aws.String(key)}
	if version != "" {
		input.VersionId = aws.String(version)
	}
	_, err := r.client.DeleteObject(ctx, input)
	return err == nil
}

func objectS3Error(operation string, err error) error {
	var response *smithyhttp.ResponseError
	if errors.As(err, &response) {
		switch response.HTTPStatusCode() {
		case http.StatusNotFound:
			return os.ErrNotExist
		case http.StatusPreconditionFailed:
			return os.ErrExist
		}
	}
	return s3OperationError(operation, err)
}

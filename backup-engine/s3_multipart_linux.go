package backup

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

const (
	s3MinimumPartBytes = 16 << 20
	s3MaximumPartBytes = 5 << 30
	s3MaximumParts     = 10_000
)

type s3ArchiveWriter struct {
	repository *s3Repository
	key        string
	file       *os.File
	partSize   int64
	growParts  bool
	pending    int64
	uploadID   string
	parts      []types.CompletedPart
}

func (r *s3Repository) uploadArchive(id string, maximumBytes uint64, write func(io.Writer) error) (s3ArchiveRef, error) {
	directory := r.profile.SpoolDirectory
	if directory == "" {
		directory = "/var/lib/bbhyper"
	}
	file, err := os.CreateTemp(directory, ".bbhyper-s3-part-")
	if err != nil {
		return s3ArchiveRef{}, err
	}
	defer file.Close()
	// Unlink the encrypted spool while it is open so a process exit releases it.
	if err := os.Remove(file.Name()); err != nil {
		return s3ArchiveRef{}, err
	}
	partSize := max(uint64(s3MinimumPartBytes), min(uint64(s3MaximumPartBytes), maximumBytes/9500+1))
	writer := &s3ArchiveWriter{repository: r, key: r.archiveKey(id), file: file, partSize: int64(partSize), growParts: maximumBytes == 0}
	defer writer.abort()
	if err := write(writer); err != nil {
		return s3ArchiveRef{}, err
	}
	ref, err := writer.finish()
	ref.ArchiveID = id
	return ref, err
}

func (w *s3ArchiveWriter) Write(data []byte) (int, error) {
	var total int
	for len(data) > 0 {
		if err := w.repository.ctx.Err(); err != nil {
			return total, err
		}
		size := min(int64(len(data)), w.partSize-w.pending)
		n, err := w.file.Write(data[:size])
		total += n
		w.pending += int64(n)
		if err != nil {
			return total, err
		}
		if int64(n) != size {
			return total, io.ErrShortWrite
		}
		data = data[n:]
		if w.pending == w.partSize {
			if err := w.flush(); err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

func (w *s3ArchiveWriter) flush() error {
	if len(w.parts) == s3MaximumParts {
		return fmt.Errorf("%w: archive exceeds the S3 multipart limit", ErrS3Repository)
	}
	r := w.repository
	if w.uploadID == "" {
		created, err := r.client.CreateMultipartUpload(r.ctx, &s3.CreateMultipartUploadInput{
			Bucket: aws.String(r.profile.Bucket), Key: aws.String(w.key), ContentType: aws.String("application/octet-stream"),
		})
		if err != nil {
			return s3OperationError("start multipart archive", err)
		}
		w.uploadID = aws.ToString(created.UploadId)
		if w.uploadID == "" {
			return ErrS3Repository
		}
	}
	number := aws.Int32(int32(len(w.parts) + 1))
	result, err := r.client.UploadPart(r.ctx, &s3.UploadPartInput{
		Bucket: aws.String(r.profile.Bucket), Key: aws.String(w.key), UploadId: aws.String(w.uploadID), PartNumber: number,
		ContentLength: aws.Int64(w.pending), Body: io.NewSectionReader(w.file, 0, w.pending),
	})
	if err != nil {
		return s3OperationError("upload encrypted archive part", err)
	}
	if aws.ToString(result.ETag) == "" {
		return ErrS3Repository
	}
	w.parts = append(w.parts, types.CompletedPart{ETag: result.ETag, PartNumber: number})
	// Grow the part size when the source has no size estimate, such as a
	// streamed database dump. Small archives still use a small local spool.
	if w.growParts && len(w.parts)%32 == 0 {
		w.partSize = min(w.partSize*2, int64(s3MaximumPartBytes))
	}
	if err := w.file.Truncate(0); err != nil {
		return err
	}
	if _, err := w.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	w.pending = 0
	return nil
}

func (w *s3ArchiveWriter) finish() (s3ArchiveRef, error) {
	r := w.repository
	if w.uploadID == "" {
		if w.pending == 0 {
			return s3ArchiveRef{}, ErrIntegrity
		}
		result, err := r.client.PutObject(r.ctx, &s3.PutObjectInput{
			Bucket: aws.String(r.profile.Bucket), Key: aws.String(w.key), ContentType: aws.String("application/octet-stream"),
			ContentLength: aws.Int64(w.pending), Body: io.NewSectionReader(w.file, 0, w.pending), IfNoneMatch: aws.String("*"),
		})
		if err != nil {
			return s3ArchiveRef{}, s3OperationError("upload encrypted archive", err)
		}
		return s3ArchiveRef{ETag: aws.ToString(result.ETag), VersionID: aws.ToString(result.VersionId)}, nil
	}
	if w.pending != 0 {
		if err := w.flush(); err != nil {
			return s3ArchiveRef{}, err
		}
	}
	result, err := r.client.CompleteMultipartUpload(r.ctx, &s3.CompleteMultipartUploadInput{
		Bucket: aws.String(r.profile.Bucket), Key: aws.String(w.key), UploadId: aws.String(w.uploadID),
		MultipartUpload: &types.CompletedMultipartUpload{Parts: w.parts},
	})
	if err != nil {
		return s3ArchiveRef{}, s3OperationError("complete encrypted archive", err)
	}
	w.uploadID = ""
	return s3ArchiveRef{ETag: aws.ToString(result.ETag), VersionID: aws.ToString(result.VersionId)}, nil
}

func (w *s3ArchiveWriter) abort() {
	if w.uploadID == "" {
		return
	}
	r := w.repository
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 10*time.Second)
	defer cancel()
	_, _ = r.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
		Bucket: aws.String(r.profile.Bucket), Key: aws.String(w.key), UploadId: aws.String(w.uploadID),
	})
}

// Archive payload consists of files, unique compressed chunks, tar framing
// and age framing. The upper bound determines the S3 part size before writing.
func offsiteArchiveSizeBound(manifest Manifest) uint64 {
	size := uint64(maxManifest + (128 << 10))
	for _, entry := range manifest.Files {
		size = addArchiveSize(size, uint64(entry.Bytes)+1024)
		if capacity, indexed := manifest.IndexedDiskCapacity(entry.Name); indexed {
			chunks := (capacity + DiskChunkBytes - 1) / DiskChunkBytes
			size = addArchiveSize(size, chunks*(maxStoredChunk+1024))
		}
	}
	return addArchiveSize(size, size/1024)
}

func addArchiveSize(a, b uint64) uint64 {
	if ^uint64(0)-a < b {
		return ^uint64(0)
	}
	return a + b
}

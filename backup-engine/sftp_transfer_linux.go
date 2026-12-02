package backup

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
)

const sftpTransferChunk = 32 << 10

func (r *sftpRepository) checkMarker(create bool) error {
	folder, err := r.client.Lstat(r.profile.RemotePath)
	if err != nil {
		return err
	}
	if !folder.IsDir() {
		return ErrSFTPRepository
	}
	verify := func(name string) error {
		file, err := r.openFile(name)
		if err != nil {
			return err
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, 64))
		if err != nil {
			return err
		}
		if string(raw) != r.profile.ID+"\n" {
			return ErrSFTPRepository
		}
		return nil
	}
	if err := verify(sftpRepositoryMarker); !errors.Is(err, os.ErrNotExist) || !create {
		return err
	}
	err = r.publish(sftpRepositoryMarker, func(output io.Writer) error {
		_, err := io.WriteString(output, r.profile.ID+"\n")
		return err
	}, verify)
	if errors.Is(err, os.ErrExist) {
		return verify(sftpRepositoryMarker)
	}
	return err
}

func (r *sftpRepository) openFile(name string) (io.ReadCloser, error) {
	filename := path.Join(r.profile.RemotePath, name)
	info, err := r.client.Lstat(filename)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrSFTPRepository
	}
	return r.client.Open(filename)
}

func (r *sftpRepository) publish(name string, write func(io.Writer) error, verify func(string) error) error {
	var random [16]byte
	rand.Read(random[:])
	temp := fmt.Sprintf(".partial-%x", random)
	staging := path.Join(r.profile.RemotePath, temp)
	final := path.Join(r.profile.RemotePath, name)
	file, err := r.client.OpenFile(staging, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	defer func() { _ = r.client.Remove(staging) }()
	err = write(sftpWriter{r, file})
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := verify(temp); err != nil {
		return err
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if err := r.client.Link(staging, final); err != nil {
		if _, existingErr := r.client.Lstat(final); existingErr == nil {
			return os.ErrExist
		}
		return err
	}
	return nil
}

type sftpWriter struct {
	remote *sftpRepository
	writer io.Writer
}

func (w sftpWriter) Write(data []byte) (total int, err error) {
	for len(data) != 0 {
		size := min(len(data), sftpTransferChunk)
		if err := w.remote.waitForTransfer(size); err != nil {
			return total, err
		}
		n, err := w.writer.Write(data[:size])
		total += n
		if err != nil {
			return total, err
		}
		if n != size {
			return total, io.ErrShortWrite
		}
		data = data[size:]
	}
	return total, nil
}

type sftpReader struct {
	remote *sftpRepository
	reader io.Reader
}

func (r sftpReader) Read(data []byte) (int, error) {
	size := min(len(data), sftpTransferChunk)
	if err := r.remote.waitForTransfer(size); err != nil {
		return 0, err
	}
	return r.reader.Read(data[:size])
}

func (r *sftpRepository) waitForTransfer(bytes int) error {
	if r.limiter == nil {
		return r.ctx.Err()
	}
	return r.limiter.WaitN(r.ctx, bytes)
}

func (r *sftpRepository) readPoint(name string, input VerificationRequest, stage *Stage) (Manifest, error) {
	file, err := r.openFile(name)
	if err != nil {
		return Manifest{}, err
	}
	defer file.Close()
	return readOffsiteArchive(r.ctx, sftpReader{r, file}, r.identity, input.PointID, input.ManifestSHA256, stage)
}

func offsiteObjectName(pointID string) string { return pointID + ".bbh.age" }

func copyPointToSFTP(ctx context.Context, registry *Repository, profile sftpRepositoryProfile, input CopyRequest) (CopyReceipt, error) {
	remote, err := connectSFTPRepository(ctx, profile)
	if err != nil {
		return CopyReceipt{}, err
	}
	defer remote.close()
	if err := remote.checkMarker(false); err != nil {
		return CopyReceipt{}, err
	}
	name := offsiteObjectName(input.PointID)
	reused, err := remote.readPoint(name, input.VerificationRequest, nil)
	if err == nil {
		return pointCopyReceipt(input, reused, true), nil
	}
	if !errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrIntegrity) {
		return CopyReceipt{}, err
	}
	if err := remote.checkDestination(); err != nil {
		return CopyReceipt{}, err
	}

	repository, err := openManagedRepository(registry.root, input.RepositoryID)
	if err != nil {
		return CopyReceipt{}, err
	}
	defer repository.Close()
	point, err := repository.OpenPoint(input.PointID)
	if err != nil {
		return CopyReceipt{}, err
	}
	defer point.Close()
	if point.SHA256 != input.ManifestSHA256 {
		return CopyReceipt{}, ErrIntegrity
	}
	err = remote.publish(name, func(output io.Writer) error {
		return writeOffsiteArchive(ctx, output, point, remote.identity.Recipient())
	}, func(staging string) error {
		_, err := remote.readPoint(staging, input.VerificationRequest, nil)
		return err
	})
	if errors.Is(err, os.ErrExist) {
		manifest, err := remote.readPoint(name, input.VerificationRequest, nil)
		if err != nil {
			return CopyReceipt{}, err
		}
		return pointCopyReceipt(input, manifest, true), nil
	}
	if err != nil {
		return CopyReceipt{}, err
	}
	return pointCopyReceipt(input, point.Manifest, false), nil
}

func FetchManagedSFTPPoint(ctx context.Context, input CopyRequest) (CopyReceipt, error) {
	return fetchSFTPPoint(ctx, ManagedRepositoriesDir, input)
}

func fetchSFTPPoint(ctx context.Context, config string, input CopyRequest) (CopyReceipt, error) {
	if !input.Valid() {
		return CopyReceipt{}, ErrIntegrity
	}
	registry, err := openDirectory(config)
	if err != nil {
		return CopyReceipt{}, err
	}
	defer registry.Close()
	profile, err := loadSFTPProfile(registry.root, input.RepositoryID)
	if err != nil {
		return CopyReceipt{}, err
	}
	destination, err := openManagedRepository(registry.root, input.DestinationRepositoryID)
	if err != nil {
		return CopyReceipt{}, err
	}
	defer destination.Close()
	stage, err := destination.Begin(input.PointID)
	if errors.Is(err, os.ErrExist) {
		return reusePointCopy(ctx, destination, input)
	}
	if err != nil {
		return CopyReceipt{}, err
	}
	defer stage.Close()
	return fetchPointIntoStage(ctx, profile, stage, input)
}

func fetchPointIntoStage(ctx context.Context, profile sftpRepositoryProfile, stage *Stage, input CopyRequest) (CopyReceipt, error) {
	manifest, err := publishSFTPPoint(ctx, profile, stage, input.VerificationRequest)
	if err != nil {
		return CopyReceipt{}, err
	}
	return pointCopyReceipt(input, manifest, false), nil
}

// DownloadManagedSFTPPoint stages an authenticated recovery point in a private
// repository owned by the caller. It does not register that repository.
func DownloadManagedSFTPPoint(ctx context.Context, input VerificationRequest, destination *Repository) error {
	if !input.Valid() {
		return ErrIntegrity
	}
	registry, err := openDirectory(ManagedRepositoriesDir)
	if err != nil {
		return err
	}
	defer registry.Close()
	profile, err := loadSFTPProfile(registry.root, input.RepositoryID)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrManagedRepository, err)
	}
	stage, err := destination.Begin(input.PointID)
	if errors.Is(err, os.ErrExist) {
		ready, err := destination.OpenPoint(input.PointID)
		if err != nil {
			return err
		}
		defer ready.Close()
		if ready.SHA256 != input.ManifestSHA256 {
			return ErrIntegrity
		}
		return ready.Verify(ctx)
	}
	if err != nil {
		return err
	}
	defer stage.Close()
	_, err = publishSFTPPoint(ctx, profile, stage, input)
	return err
}

func publishSFTPPoint(ctx context.Context, profile sftpRepositoryProfile, stage *Stage, input VerificationRequest) (Manifest, error) {
	remote, err := connectSFTPRepository(ctx, profile)
	if err != nil {
		return Manifest{}, err
	}
	defer remote.close()
	if err := remote.checkMarker(false); err != nil {
		return Manifest{}, err
	}
	manifest, err := remote.readPoint(offsiteObjectName(input.PointID), input, stage)
	if err != nil {
		return Manifest{}, err
	}
	if err := ctx.Err(); err != nil {
		return Manifest{}, err
	}
	if err := stage.Publish(); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

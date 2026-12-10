package backup

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

const (
	replicaTransferMarker = "bbhyper-disk-replica-v1"
	replicaTransferEnd    = "bbhyper-disk-replica-complete"
)

func (s ReplicaTransferSpec) marker() string {
	return s.BasePointID + "\n" + s.BaseManifestSHA256 + "\n"
}

// CheckReplicaTransfer identifies the sealed source generation and its
// optional base before granting a peer access. The stream verifies disk data.
func (r *Repository) CheckReplicaTransfer(spec ReplicaTransferSpec) error {
	if !r.replica || !spec.Valid() {
		return ErrIntegrity
	}
	point, err := r.openReplicaTransferPoint(spec.VMID, spec.PointID, spec.ManifestSHA256)
	if err != nil {
		return err
	}
	point.Close()
	if spec.BasePointID == "" {
		return nil
	}
	base, err := r.openReplicaTransferPoint(spec.VMID, spec.BasePointID, spec.BaseManifestSHA256)
	if err != nil {
		return errors.Join(ErrReplicaTransferBase, err)
	}
	base.Close()
	return nil
}

// WriteReplicaPoint streams one immutable QCOW2 replica generation. Its caller
// provides an authenticated, confidential transport such as SSH.
func (r *Repository) WriteReplicaPoint(ctx context.Context, output io.Writer, spec ReplicaTransferSpec) error {
	if !r.replica || !spec.Valid() {
		return ErrIntegrity
	}
	point, err := r.openReplicaTransferPoint(spec.VMID, spec.PointID, spec.ManifestSHA256)
	if err != nil {
		return err
	}
	defer point.Close()
	base, chunks, err := r.openReplicaTransferBase(ctx, spec)
	if err != nil {
		return err
	}
	if base != nil {
		defer base.Close()
	}
	archive := tar.NewWriter(output)
	if err := writeArchiveMetadata(archive, replicaTransferMarker, spec.marker()); err != nil {
		return err
	}
	if err := writeArchivePoint(ctx, archive, point, chunks); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := archive.Close(); err != nil {
		return err
	}
	_, err = io.WriteString(output, replicaTransferEnd+spec.ManifestSHA256)
	return err
}

// ReceiveReplicaPoint validates content against the requested manifest and
// publishes it only after the sender terminates the stream successfully.
func (r *Repository) ReceiveReplicaPoint(ctx context.Context, input io.Reader, spec ReplicaTransferSpec) (ReplicaTransferReceipt, error) {
	if !r.replica || !spec.Valid() {
		return ReplicaTransferReceipt{}, ErrIntegrity
	}
	base, chunks, err := r.openReplicaTransferBase(ctx, spec)
	if err != nil {
		return ReplicaTransferReceipt{}, err
	}
	if base != nil {
		defer base.Close()
	}
	stage, err := r.BeginWithContext(ctx, spec.PointID)
	reused := errors.Is(err, os.ErrExist)
	if err != nil && !reused {
		return ReplicaTransferReceipt{}, err
	}
	if stage != nil {
		defer stage.Close()
	}
	reader := &replicaTransferReader{Reader: contextReader{ctx, input}}
	manifest, raw, err := readReplicaPoint(ctx, reader, spec, stage, base, chunks)
	if err != nil {
		return ReplicaTransferReceipt{}, err
	}
	if reused {
		point, err := r.openReplicaTransferPoint(spec.VMID, spec.PointID, spec.ManifestSHA256)
		if err != nil {
			return ReplicaTransferReceipt{}, err
		}
		defer point.Close()
		if err := point.Verify(ctx); err != nil {
			return ReplicaTransferReceipt{}, err
		}
		if err := r.dir.Sync(); err != nil {
			return ReplicaTransferReceipt{}, err
		}
	} else {
		if _, err := stage.sealManifest(raw); err != nil {
			return ReplicaTransferReceipt{}, err
		}
		if err := ctx.Err(); err != nil {
			return ReplicaTransferReceipt{}, err
		}
		if err := stage.Publish(); err != nil {
			return ReplicaTransferReceipt{}, err
		}
	}
	return ReplicaTransferReceipt{ReplicaTransferSpec: spec, CapturedAt: manifest.CreatedAt,
		ConfirmedAt: time.Now().UTC(), BytesReceived: reader.bytes, Live: manifest.LiveReplica, Reused: reused}, nil
}

func readReplicaPoint(ctx context.Context, input io.Reader, spec ReplicaTransferSpec, stage *Stage, base *Point, chunks map[chunkID]int) (Manifest, []byte, error) {
	archive := tar.NewReader(input)
	marker, err := readOffsiteMetadata(archive, replicaTransferMarker, int64(len(spec.marker())))
	if err != nil || string(marker) != spec.marker() {
		return Manifest{}, nil, errors.Join(fmt.Errorf("%w: replica transfer base", ErrIntegrity), err)
	}
	manifest, raw, err := readArchiveManifest(archive, spec.PointID, spec.ManifestSHA256)
	if err != nil || manifest.VMID != spec.VMID || manifest.ChunkedDisk == nil {
		return Manifest{}, nil, errors.Join(ErrIntegrity, err)
	}
	if err := readArchivePointFiles(ctx, archive, manifest, stage, base, chunks); err != nil {
		return Manifest{}, nil, err
	}
	if _, err := archive.Next(); err != io.EOF {
		return Manifest{}, nil, errors.Join(ErrIntegrity, err)
	}
	expectedEnd := replicaTransferEnd + spec.ManifestSHA256
	end := make([]byte, len(expectedEnd))
	if _, err := io.ReadFull(input, end); err != nil || string(end) != expectedEnd {
		return Manifest{}, nil, errors.Join(ErrIntegrity, err)
	}
	var tail [1]byte
	if n, err := io.ReadFull(input, tail[:]); n != 0 || err != io.EOF {
		return Manifest{}, nil, errors.Join(ErrIntegrity, err)
	}
	return manifest, raw, ctx.Err()
}

func (r *Repository) openReplicaTransferPoint(vmID, pointID, digest string) (*Point, error) {
	point, err := r.OpenPoint(pointID)
	if err != nil {
		return nil, err
	}
	if point.SHA256 != digest || point.Manifest.VMID != vmID || point.Manifest.ChunkedDisk == nil {
		point.Close()
		return nil, ErrIntegrity
	}
	return point, nil
}

func (r *Repository) openReplicaTransferBase(ctx context.Context, spec ReplicaTransferSpec) (*Point, map[chunkID]int, error) {
	if spec.BasePointID == "" {
		return nil, nil, nil
	}
	base, err := r.openReplicaTransferPoint(spec.VMID, spec.BasePointID, spec.BaseManifestSHA256)
	if err != nil {
		return nil, nil, errors.Join(ErrReplicaTransferBase, err)
	}
	chunks := make(map[chunkID]int)
	if err := base.walkChunkedIndexes(ctx, func(_ int64, length int, id chunkID) error {
		if previous, found := chunks[id]; found && previous != length {
			return ErrIntegrity
		}
		chunks[id] = length
		return nil
	}); err != nil {
		base.Close()
		return nil, nil, errors.Join(ErrReplicaTransferBase, err)
	}
	return base, chunks, nil
}

type replicaTransferReader struct {
	io.Reader
	bytes int64
}

func (r *replicaTransferReader) Read(buffer []byte) (int, error) {
	n, err := r.Reader.Read(buffer)
	r.bytes += int64(n)
	return n, err
}

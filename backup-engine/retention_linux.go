package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

const retentionProtectionFile = ".bbhyper-retention-protection.json"
const retentionProtectionPending = ".bbhyper-retention-protection.pending"

func (r *Repository) PlanRetention(ctx context.Context, policy RetentionPolicy, now time.Time) (RetentionPlan, error) {
	if !policy.Valid() || now.IsZero() {
		return RetentionPlan{}, ErrRetentionPolicy
	}
	lock, err := r.lock(unix.LOCK_SH)
	if err != nil {
		return RetentionPlan{}, err
	}
	defer lock.Close()
	return r.planRetention(ctx, policy, now)
}

func (r *Repository) planRetention(ctx context.Context, policy RetentionPolicy, now time.Time) (RetentionPlan, error) {
	identity, err := r.CheckpointNamespace()
	if err != nil {
		return RetentionPlan{}, err
	}
	ids, err := r.pointIDs()
	if err != nil {
		return RetentionPlan{}, err
	}
	points := make([]RetentionPoint, 0, len(ids))
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return RetentionPlan{}, err
		}
		point, err := r.OpenPoint(id)
		if err != nil {
			return RetentionPlan{}, fmt.Errorf("recovery point %s: %w", id, err)
		}
		protection, err := point.retentionProtection()
		point.Close()
		if err != nil {
			return RetentionPlan{}, fmt.Errorf("recovery point %s: %w", id, err)
		}
		points = append(points, RetentionPoint{ID: id, VMID: point.Manifest.VMID, ManifestSHA256: point.SHA256,
			CreatedAt: point.Manifest.CreatedAt, RetentionProtection: protection})
	}
	return selectRetention(identity, policy, now, points)
}

func (p *Point) retentionProtection() (RetentionProtection, error) {
	var protection RetentionProtection
	data, err := readMetadata(p.root, retentionProtectionFile, 1024)
	if errors.Is(err, os.ErrNotExist) {
		return protection, nil
	}
	if err != nil {
		return protection, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var stored *RetentionProtection
	if decoder.Decode(&stored) != nil || stored == nil || decoder.Decode(new(any)) != io.EOF {
		return protection, ErrIntegrity
	}
	canonical, err := json.Marshal(stored)
	if err != nil || !bytes.Equal(data, canonical) {
		return protection, ErrIntegrity
	}
	return *stored, nil
}

func (r *Repository) SetRetentionProtection(ctx context.Context, id, digest string, protection RetentionProtection) error {
	if !ValidID(id) || !digestPattern.MatchString(digest) {
		return ErrRetentionPolicy
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	lock, err := r.lock(unix.LOCK_EX)
	if err != nil {
		return err
	}
	defer lock.Close()
	point, err := r.OpenPoint(id)
	if err != nil {
		return err
	}
	defer point.Close()
	if point.SHA256 != digest {
		return ErrRetentionChanged
	}
	previous, err := point.retentionProtection()
	if err != nil {
		return err
	}
	if previous == protection {
		return nil
	}
	data, err := json.Marshal(protection)
	if err != nil {
		return err
	}
	if err := point.root.Remove(retentionProtectionPending); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	defer point.root.Remove(retentionProtectionPending)
	if err := writeMetadata(point.root, retentionProtectionPending, data); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := point.root.Rename(retentionProtectionPending, retentionProtectionFile); err != nil {
		return err
	}
	return point.dir.Sync()
}

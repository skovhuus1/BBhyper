package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

const (
	retentionJournalName   = ".bbhyper-retention-active.json"
	retentionReceiptPrefix = ".bbhyper-retention-complete-"
	retiredPointPrefix     = ".bbhyper-retired-"
	maxRetentionRecord     = 64 << 20
)

type retentionApproval struct {
	PlanID     string          `json:"planId"`
	Repository string          `json:"repository"`
	AsOf       time.Time       `json:"asOf"`
	Policy     RetentionPolicy `json:"policy"`
}

type retentionCandidate struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
}

type retentionJournal struct {
	Approval   retentionApproval    `json:"approval"`
	Candidates []retentionCandidate `json:"candidates"`
}

type retentionReceipt struct {
	Approval retentionApproval `json:"approval"`
	Result   RetentionResult   `json:"result"`
}

// ApplyRetention expires only points from an approved preview. It records the
// operation before renaming any point and persists its result before removing
// retired directories. The same approval resumes an interrupted operation.
// Shared chunks are collected separately against the resulting live catalog.
func (r *Repository) ApplyRetention(ctx context.Context, policy RetentionPolicy, now time.Time, planID string) (RetentionResult, error) {
	if !policy.Valid() || now.IsZero() || !digestPattern.MatchString(planID) {
		return RetentionResult{}, ErrRetentionPolicy
	}
	if err := ctx.Err(); err != nil {
		return RetentionResult{}, err
	}
	writer, err := r.lock(unix.LOCK_EX)
	if err != nil {
		return RetentionResult{}, err
	}
	defer writer.Close()
	identity, err := r.CheckpointNamespace()
	if err != nil {
		return RetentionResult{}, err
	}
	approval := retentionApproval{PlanID: planID, Repository: identity, AsOf: now.UTC(), Policy: policy}
	journal, err := r.activeRetention(approval)
	if err != nil {
		return RetentionResult{}, err
	}
	if journal == nil {
		receipt, err := r.retentionReceipt(planID)
		if err != nil {
			return RetentionResult{}, err
		}
		if receipt != nil {
			if receipt.Approval != approval {
				return RetentionResult{}, ErrRetentionChanged
			}
			return receipt.Result, nil
		}
	}
	lease, err := r.lockReaders(unix.LOCK_EX)
	if err != nil {
		return RetentionResult{}, err
	}
	defer lease.Close()
	points, err := r.retentionPoints(ctx)
	if err != nil {
		return RetentionResult{}, err
	}
	if journal == nil {
		journal, err = r.prepareRetention(ctx, approval, points)
		if err != nil {
			return RetentionResult{}, err
		}
	}
	return r.applyRetention(ctx, *journal, points)
}

func (r *Repository) prepareRetention(ctx context.Context, approval retentionApproval, points []RetentionPoint) (*retentionJournal, error) {
	preview, err := selectRetention(approval.Repository, approval.Policy, approval.AsOf, points)
	if err != nil {
		return nil, err
	}
	if preview.ID != approval.PlanID {
		return nil, ErrRetentionChanged
	}
	journal := &retentionJournal{Approval: approval}
	for _, point := range preview.Points {
		if !point.Keep {
			journal.Candidates = append(journal.Candidates, retentionCandidate{ID: point.ID, SHA256: point.ManifestSHA256})
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := r.publishRetentionRecord(retentionJournalName, journal); err != nil {
		return nil, err
	}
	return journal, nil
}

func (r *Repository) applyRetention(ctx context.Context, journal retentionJournal, points []RetentionPoint) (RetentionResult, error) {
	// An interrupted publish may have linked the journal before syncing it.
	if err := r.dir.Sync(); err != nil {
		return RetentionResult{}, err
	}
	retired, points, err := r.retiredPoints(ctx, journal.Candidates, points)
	if err != nil {
		return RetentionResult{}, err
	}
	approval := journal.Approval
	preview, err := selectRetention(approval.Repository, approval.Policy, approval.AsOf, points)
	if err != nil {
		return RetentionResult{}, err
	}
	current := make(map[string]RetentionPoint, len(preview.Points))
	for _, point := range preview.Points {
		current[point.ID] = point
	}
	result := RetentionResult{PlanID: approval.PlanID, ExpiredPointIDs: []string{}, KeptPointIDs: []string{}}
	fd := int(r.dir.Fd())
	for _, candidate := range journal.Candidates {
		if err := ctx.Err(); err != nil {
			return RetentionResult{}, err
		}
		if retired[candidate.ID] {
			result.ExpiredPointIDs = append(result.ExpiredPointIDs, candidate.ID)
			continue
		}
		point := current[candidate.ID]
		if point.Keep || point.ManifestSHA256 != candidate.SHA256 {
			result.KeptPointIDs = append(result.KeptPointIDs, candidate.ID)
			continue
		}
		if err := unix.Renameat2(fd, candidate.ID, fd, retiredPointPrefix+candidate.ID, unix.RENAME_NOREPLACE); err != nil {
			return RetentionResult{}, err
		}
		result.ExpiredPointIDs = append(result.ExpiredPointIDs, candidate.ID)
	}
	if err := r.dir.Sync(); err != nil {
		return RetentionResult{}, err
	}
	receipt := retentionReceipt{Approval: approval, Result: result}
	if err := r.publishRetentionRecord(retentionReceiptPrefix+approval.PlanID, receipt); err != nil {
		return RetentionResult{}, err
	}
	if err := r.finishRetention(journal, receipt); err != nil {
		return RetentionResult{}, err
	}
	return result, nil
}

func (r *Repository) retiredPoints(ctx context.Context, candidates []retentionCandidate, points []RetentionPoint) (map[string]bool, []RetentionPoint, error) {
	live := make(map[string]bool, len(points))
	for _, point := range points {
		live[point.ID] = true
	}
	retired := make(map[string]bool)
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		name := retiredPointPrefix + candidate.ID
		_, err := r.root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) && live[candidate.ID] {
			continue
		}
		if err != nil || live[candidate.ID] {
			return nil, nil, fmt.Errorf("%w: recovery point %s", ErrRetentionChanged, candidate.ID)
		}
		point, err := r.retentionPoint(candidate.ID, name)
		if err != nil {
			return nil, nil, err
		}
		if point.ManifestSHA256 != candidate.SHA256 || point.ManualHold || point.Protected {
			return nil, nil, ErrIntegrity
		}
		retired[candidate.ID] = true
		points = append(points, point)
	}
	return retired, points, nil
}

func (r *Repository) activeRetention(approval retentionApproval) (*retentionJournal, error) {
	journal, err := readRetentionRecord[retentionJournal](r.root, retentionJournalName)
	if err != nil || journal == nil {
		return nil, err
	}
	if !digestPattern.MatchString(journal.Approval.PlanID) || !journal.Approval.Policy.Valid() || journal.Approval.AsOf.IsZero() {
		return nil, ErrIntegrity
	}
	seen := make(map[string]bool, len(journal.Candidates))
	for _, candidate := range journal.Candidates {
		if !ValidID(candidate.ID) || !digestPattern.MatchString(candidate.SHA256) || seen[candidate.ID] {
			return nil, ErrIntegrity
		}
		seen[candidate.ID] = true
	}
	if journal.Approval.Repository != approval.Repository {
		return nil, ErrRetentionChanged
	}
	receipt, err := r.retentionReceipt(journal.Approval.PlanID)
	if err != nil {
		return nil, err
	}
	if receipt != nil {
		return nil, r.finishRetention(*journal, *receipt)
	}
	if journal.Approval != approval {
		return nil, ErrBusy
	}
	return journal, nil
}

func (r *Repository) retentionReceipt(planID string) (*retentionReceipt, error) {
	receipt, err := readRetentionRecord[retentionReceipt](r.root, retentionReceiptPrefix+planID)
	if err != nil || receipt == nil {
		return nil, err
	}
	if receipt.Approval.PlanID != planID || receipt.Result.PlanID != planID {
		return nil, ErrIntegrity
	}
	seen := make(map[string]bool)
	for _, ids := range [][]string{receipt.Result.ExpiredPointIDs, receipt.Result.KeptPointIDs} {
		for _, id := range ids {
			if !ValidID(id) || seen[id] {
				return nil, ErrIntegrity
			}
			seen[id] = true
		}
	}
	return receipt, nil
}

func (r *Repository) finishRetention(journal retentionJournal, receipt retentionReceipt) error {
	if journal.Approval != receipt.Approval || len(journal.Candidates) != len(receipt.Result.ExpiredPointIDs)+len(receipt.Result.KeptPointIDs) {
		return ErrIntegrity
	}
	candidates := make(map[string]bool, len(journal.Candidates))
	for _, candidate := range journal.Candidates {
		candidates[candidate.ID] = true
	}
	for _, ids := range [][]string{receipt.Result.ExpiredPointIDs, receipt.Result.KeptPointIDs} {
		for _, id := range ids {
			if !candidates[id] {
				return ErrIntegrity
			}
		}
	}
	// The completed receipt must survive before any tombstone is deleted.
	if err := r.dir.Sync(); err != nil {
		return err
	}
	for _, id := range receipt.Result.ExpiredPointIDs {
		if err := r.root.RemoveAll(retiredPointPrefix + id); err != nil {
			return err
		}
	}
	if err := r.dir.Sync(); err != nil {
		return err
	}
	if err := r.root.Remove(retentionJournalName); err != nil {
		return err
	}
	return r.dir.Sync()
}

func readRetentionRecord[T any](root *os.Root, name string) (*T, error) {
	data, err := readMetadata(root, name, maxRetentionRecord)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var record *T
	if err := json.Unmarshal(data, &record); err != nil || record == nil {
		return nil, ErrIntegrity
	}
	canonical, err := json.Marshal(record)
	if err != nil || !bytes.Equal(data, canonical) {
		return nil, ErrIntegrity
	}
	return record, nil
}

func (r *Repository) publishRetentionRecord(name string, record any) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(data) > maxRetentionRecord {
		return ErrRetentionPolicy
	}
	return publishMetadata(r.dir, name, data)
}

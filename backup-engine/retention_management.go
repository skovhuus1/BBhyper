package backup

import "time"

const RetentionPageSize = 25

type GarbageCollectionResult struct {
	RemovedChunks      uint64 `json:"removedChunks"`
	RemovedStoredBytes uint64 `json:"removedStoredBytes"`
}

type RetentionPreviewQuery struct {
	RepositoryID   string          `json:"repositoryId"`
	Policy         RetentionPolicy `json:"policy"`
	AsOf           time.Time       `json:"asOf"`
	Offset         int             `json:"offset,omitempty"`
	ExpectedPlanID string          `json:"expectedPlanId,omitempty"`
}

func (query RetentionPreviewQuery) Valid() bool {
	return ValidID(query.RepositoryID) && query.Policy.Valid() && !query.AsOf.IsZero() && query.Offset >= 0 &&
		(query.Offset == 0 && query.ExpectedPlanID == "" || digestPattern.MatchString(query.ExpectedPlanID))
}

type RetentionPreviewPage struct {
	PlanID      string           `json:"planId"`
	AsOf        time.Time        `json:"asOf"`
	Points      []RetentionPoint `json:"points"`
	PointCount  int              `json:"pointCount"`
	ExpireCount int              `json:"expireCount"`
	NextOffset  *int             `json:"nextOffset,omitempty"`
}

func (page RetentionPreviewPage) Valid(query RetentionPreviewQuery) bool {
	if !digestPattern.MatchString(page.PlanID) || !page.AsOf.Equal(query.AsOf) ||
		(query.ExpectedPlanID != "" && page.PlanID != query.ExpectedPlanID) ||
		page.PointCount < 0 || page.ExpireCount < 0 || page.ExpireCount > page.PointCount {
		return false
	}
	start := min(query.Offset, page.PointCount)
	end := start + min(RetentionPageSize, page.PointCount-start)
	if len(page.Points) != end-start || (end < page.PointCount) != (page.NextOffset != nil) ||
		(page.NextOffset != nil && *page.NextOffset != end) {
		return false
	}
	for _, point := range page.Points {
		if !ValidID(point.ID) || !ValidID(point.VMID) || point.CreatedAt.IsZero() || !digestPattern.MatchString(point.ManifestSHA256) ||
			(query.Policy.VMID != "" && point.VMID != query.Policy.VMID) ||
			((point.ManualHold || point.Protected || point.CreatedAt.After(page.AsOf)) && !point.Keep) {
			return false
		}
	}
	return true
}

const (
	RetentionApply   = "apply"
	RetentionProtect = "protect"
	RetentionCollect = "collect"
)

type RetentionRun struct {
	PlanID string          `json:"planId"`
	AsOf   time.Time       `json:"asOf"`
	Policy RetentionPolicy `json:"policy"`
}

type RetentionProtectionChange struct {
	PointID        string              `json:"pointId"`
	ManifestSHA256 string              `json:"manifestSha256"`
	Previous       RetentionProtection `json:"previous"`
	Protection     RetentionProtection `json:"protection"`
}

type RetentionRequest struct {
	RepositoryID string                     `json:"repositoryId"`
	Operation    string                     `json:"operation"`
	Run          *RetentionRun              `json:"run,omitempty"`
	Change       *RetentionProtectionChange `json:"change,omitempty"`
}

func (request RetentionRequest) Valid() bool {
	if !ValidID(request.RepositoryID) {
		return false
	}
	switch request.Operation {
	case RetentionApply:
		return request.Change == nil && request.Run != nil && request.Run.Policy.Valid() && !request.Run.AsOf.IsZero() &&
			digestPattern.MatchString(request.Run.PlanID)
	case RetentionProtect:
		return request.Run == nil && request.Change != nil && ValidID(request.Change.PointID) &&
			digestPattern.MatchString(request.Change.ManifestSHA256) && request.Change.Protection != request.Change.Previous
	case RetentionCollect:
		return request.Run == nil && request.Change == nil
	default:
		return false
	}
}

type RetentionReceipt struct {
	RepositoryID string                   `json:"repositoryId"`
	Operation    string                   `json:"operation"`
	PlanID       string                   `json:"planId,omitempty"`
	ExpiredCount int                      `json:"expiredCount"`
	KeptCount    int                      `json:"keptCount"`
	Protection   *RetentionProtection     `json:"protection,omitempty"`
	Collection   *GarbageCollectionResult `json:"collection,omitempty"`
}

type RetentionStatus struct {
	State     string            `json:"state"`
	ErrorCode string            `json:"errorCode,omitempty"`
	Receipt   *RetentionReceipt `json:"receipt,omitempty"`
}

func (status RetentionStatus) Valid(request RetentionRequest) bool {
	switch status.State {
	case "pending":
		return status.Receipt == nil && status.ErrorCode == ""
	case "failed":
		switch status.ErrorCode {
		case "backup_retention_changed", "backup_catalog_integrity", "backup_catalog_missing", "backup_repository_unavailable", "backup_retention_failed":
			return status.Receipt == nil
		default:
			return false
		}
	case "completed":
		if status.Receipt == nil || status.ErrorCode != "" {
			return false
		}
	default:
		return false
	}
	receipt := status.Receipt
	if receipt.RepositoryID != request.RepositoryID || receipt.Operation != request.Operation || receipt.ExpiredCount < 0 || receipt.KeptCount < 0 {
		return false
	}
	switch request.Operation {
	case RetentionApply:
		return request.Run != nil && receipt.PlanID == request.Run.PlanID && receipt.Protection == nil && receipt.Collection == nil
	case RetentionProtect:
		return request.Change != nil && receipt.Protection != nil && *receipt.Protection == request.Change.Protection &&
			receipt.PlanID == "" && receipt.ExpiredCount == 0 && receipt.KeptCount == 0 && receipt.Collection == nil
	case RetentionCollect:
		return receipt.Collection != nil && receipt.PlanID == "" && receipt.ExpiredCount == 0 && receipt.KeptCount == 0 && receipt.Protection == nil
	default:
		return false
	}
}

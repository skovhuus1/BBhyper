package backup

import (
	"context"
	"slices"
)

func PreviewManagedRetention(ctx context.Context, query RetentionPreviewQuery) (RetentionPreviewPage, error) {
	if !query.Valid() {
		return RetentionPreviewPage{}, ErrRetentionPolicy
	}
	repository, err := OpenRegisteredRepository(query.RepositoryID)
	if err != nil {
		return RetentionPreviewPage{}, err
	}
	defer repository.Close()
	plan, err := repository.PlanRetention(ctx, query.Policy, query.AsOf)
	if err != nil {
		return RetentionPreviewPage{}, err
	}
	return retentionPreviewPage(plan, query)
}

func retentionPreviewPage(plan RetentionPlan, query RetentionPreviewQuery) (RetentionPreviewPage, error) {
	if query.ExpectedPlanID != "" && plan.ID != query.ExpectedPlanID {
		return RetentionPreviewPage{}, ErrRetentionChanged
	}
	if query.Policy.VMID != "" {
		plan.Points = slices.DeleteFunc(plan.Points, func(point RetentionPoint) bool { return point.VMID != query.Policy.VMID })
	}
	page := RetentionPreviewPage{PlanID: plan.ID, AsOf: plan.AsOf, PointCount: len(plan.Points)}
	for _, point := range plan.Points {
		if !point.Keep {
			page.ExpireCount++
		}
	}
	start := min(query.Offset, page.PointCount)
	end := start + min(RetentionPageSize, page.PointCount-start)
	page.Points = append(make([]RetentionPoint, 0, end-start), plan.Points[start:end]...)
	if end < page.PointCount {
		page.NextOffset = &end
	}
	return page, nil
}

func RunManagedRetention(ctx context.Context, request RetentionRequest) (RetentionReceipt, error) {
	if !request.Valid() {
		return RetentionReceipt{}, ErrRetentionPolicy
	}
	repository, err := OpenRegisteredRepository(request.RepositoryID)
	if err != nil {
		return RetentionReceipt{}, err
	}
	defer repository.Close()
	return repository.runRetention(ctx, request)
}

func (r *Repository) runRetention(ctx context.Context, request RetentionRequest) (RetentionReceipt, error) {
	receipt := RetentionReceipt{RepositoryID: request.RepositoryID, Operation: request.Operation}
	switch request.Operation {
	case RetentionApply:
		run := request.Run
		result, err := r.ApplyRetention(ctx, run.Policy, run.AsOf, run.PlanID)
		receipt.PlanID, receipt.ExpiredCount, receipt.KeptCount = result.PlanID, len(result.ExpiredPointIDs), len(result.KeptPointIDs)
		return receipt, err
	case RetentionProtect:
		change := request.Change
		err := r.setRetentionProtection(ctx, change.PointID, change.ManifestSHA256, &change.Previous, change.Protection)
		receipt.Protection = &change.Protection
		return receipt, err
	case RetentionCollect:
		result, err := r.CollectUnreferencedChunks(ctx)
		receipt.Collection = &result
		return receipt, err
	default:
		return RetentionReceipt{}, ErrRetentionPolicy
	}
}

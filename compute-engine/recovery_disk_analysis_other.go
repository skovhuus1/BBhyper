//go:build !linux

package compute

import "context"

func InspectRecoveryQCOW2(context.Context, RecoveryDiskAnalysisRequest) (RecoveryDiskAnalysis, error) {
	return RecoveryDiskAnalysis{}, ErrRecoveryAnalysisUnavailable
}

//go:build !linux

package compute

import "context"

func ConfiguredISOSharing() bool { return false }

func VerifySharedISO(context.Context, ISOShareRequest) (ISOShareResult, error) {
	return ISOShareResult{}, ErrISOShare
}

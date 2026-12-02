//go:build !linux

package compute

import "context"

func ConfiguredISOSharing() bool { return false }

func FingerprintExternalISO(context.Context, ExternalISO) (string, int64, error) {
	return "", 0, ErrISOStore
}

func VerifySharedISO(context.Context, ISOShareRequest) (ISOShareResult, error) {
	return ISOShareResult{}, ErrISOShare
}

//go:build !linux

package compute

import (
	"context"
	"errors"
)

func pinThreads(_ context.Context, _ string, r Reservation) error {
	if r.CPUs != "" {
		return errors.New("vCPU pinning requires Linux")
	}
	return nil
}

//go:build !linux

package compute

import (
	"context"
	"errors"
)

func ReadGuestAgent(context.Context, Definition) (GuestAgentReport, error) {
	return GuestAgentReport{}, errors.New("QEMU guest-agent observations require a Linux host")
}
